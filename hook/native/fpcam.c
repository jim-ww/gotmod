// First-person plugin (gotmod-fp.dll), loaded and reloaded by the hook
// DLL, which owns the detours and calls in here (see plugin_windows.c).
//
// Camera: the game's SetTransform(entity, matrix) (exe+7ec160) lands in
// fp_set_transform. For the camera entity it keeps the rotation and moves
// the position to the followed character's head bone.
#include <windows.h>
#include <math.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "plugin.h"

// plog appends a line to gotmod-hook.log next to the game exe.
static void plog(const char *format, ...) {
	char path[MAX_PATH], line[1024];
	DWORD n = GetModuleFileNameA(NULL, path, MAX_PATH);
	while (n > 0 && path[n - 1] != '\\')
		n--;
	if (n == 0 || n + 16 > MAX_PATH)
		return;
	strcpy(path + n, "gotmod-hook.log");
	SYSTEMTIME t;
	GetLocalTime(&t);
	int k = snprintf(line, sizeof line, "%02d:%02d:%02d.%03d   fp.dll: ", t.wHour, t.wMinute, t.wSecond, t.wMilliseconds);
	va_list ap;
	va_start(ap, format);
	k += vsnprintf(line + k, sizeof line - k - 2, format, ap);
	va_end(ap);
	if (k > (int)sizeof line - 2)
		k = sizeof line - 2;
	line[k++] = '\n';
	HANDLE f = CreateFileA(path, FILE_APPEND_DATA, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_ALWAYS, 0, NULL);
	if (f == INVALID_HANDLE_VALUE)
		return;
	DWORD w;
	WriteFile(f, line, k, &w, NULL);
	CloseHandle(f);
}

typedef void (*update_world_fn)(char *ent);

static update_world_fn update_world; // exe+7ed500, tail of the original
static DWORD64 cam_global;            // exe+1edbe48: pointer to camera entity
static volatile LONG fp_enabled;
static int bones_off = 0x278; // character -> world bone matrices
static int bone_idx = 18;     // head joint
static float fwd_off = 10;    // cm along camera forward
static float up_off = 4;      // cm world up
// extra eye offset while aiming (cm in the camera frame), so the bow and
// arm of the game's aim pose do not cover the crosshair; blended in by aim
static float aim_right = -12, aim_up, aim_fwd;
static volatile float aim; // 0 = not aiming, 1 = aiming (from the FOV zoom)
static float game_fov = 60.88f; // the game's normal vertical FOV, degrees; 0 = learn it

// Shared with the body hook, refreshed once per frame by the camera path.
static char *volatile player;    // followed character
static volatile float cam_yaw;   // radians, from the game's camera forward
static volatile int player_moving;
static float last_pos[3];
static LARGE_INTEGER last_t;

// pitch limits (radians, up positive) and the driver angle to clamp
static float pitch_down = 1.5707963f, pitch_up = 1.5707963f;
static int drv_angle_off = -1; // byte offset of the pitch angle in the driver, -1 = render clamp only
static float drv_angle_sign = 1;
static DWORD64 driver_ret;         // return address of the driver's SetTransform call
static char *volatile last_driver; // camera driver seen by the last frame
// 1 while the last camera transform came from the gameplay follow driver;
// cutscene and other cameras set it from elsewhere and are left alone
static volatile int gameplay_cam;

// chest bone: its axis row gives the torso direction; stances twist it away
// from the entity facing
static int chest_idx = 11, chest_axis = 2;

// Settings the plugin reads itself from gotmod-fp.ini (see load_ini).
static int sink_bone = -1;        // bone the hidden head is moved to, -1 = chest_bone
static int neck_bone = 15;        // with the head bone: the neck's up direction
static float hide_radius = 25;    // cm around the head joint: face and hair bones moved away
static float hide_below = 5;      // cm below the head joint still moved (lower: collar, kept)
static float yaw_max = 3.14159265f; // max look sideways from the chest while the body does not follow (pi = off)
static int yaw_angle_off = 0x68;  // byte offset of the driver's yaw angle (radians), -1 = clamp the view only
static float yaw_angle_sign = 1;

static int sink_target(void) { return sink_bone >= 0 ? sink_bone : chest_idx; }
static volatile float chest_offset; // chest yaw - entity yaw
static volatile float chest_yaw;
// eye point in the head frame (see head_frame); eye_blend 0 = offset along the view
// (fwd_off/up_off), 1 = fixed to the head, so head swings can't sweep the
// skull over the camera
static float eye_local[3];
static float eye_blend;

// Head hiding: bones hide_first..hide_last (the head and its face rig) are
// hidden right after the game poses them, before skinning. Linear-skinned
// meshes collapse when their bones are shrunk; dual-quaternion skinned ones
// (face, hair) ignore scale, so those bones are also moved into the chest.
// hide_first < 0 = off.
static int hide_first = -1, hide_last = -1;
static volatile DWORD64 player_bones; // bone array of the followed character
static volatile int player_n = 656;   // bones in it

static float pitch_down_side = 0.6108652f; // 35 degrees, when looking side_ref away from the chest
static float side_ref = 1.2217f;           // 70 degrees

static float wrap(float a) {
	while (a > 3.14159265f)
		a -= 6.2831853f;
	while (a < -3.14159265f)
		a += 6.2831853f;
	return a;
}

static int safe_read(DWORD64 addr, void *out, SIZE_T n) {
	SIZE_T got = 0;
	return addr && ReadProcessMemory(GetCurrentProcess(), (void *)addr, out, n, &got) && got == n;
}

static float clampf(float v, float lo, float hi) { return v < lo ? lo : v > hi ? hi : v; }

// clamp_pitch rebuilds rows 0 (forward), 1 (right), 2 (up) with the
// forward pitch limited, keeping yaw. Returns the pitch overshoot.
static float clamp_pitch(float *t, float lim_down, float lim_up) {
	float fz = clampf(t[2], -1, 1);
	float p = asinf(fz);
	float pc = clampf(p, -lim_down, lim_up);
	if (pc == p)
		return 0;
	float hx = t[0], hy = t[1], hl = sqrtf(hx * hx + hy * hy);
	if (hl < 1e-4f) { // looking straight up/down: yaw from the up vector
		hx = -t[8] * (fz > 0 ? 1 : -1);
		hy = -t[9] * (fz > 0 ? 1 : -1);
		hl = sqrtf(hx * hx + hy * hy);
		if (hl < 1e-4f)
			return 0;
	}
	hx /= hl;
	hy /= hl;
	float c = cosf(pc), sn = sinf(pc);
	float f[3] = {c * hx, c * hy, sn};
	float r[3] = {t[4], t[5], 0};
	float rl = sqrtf(r[0] * r[0] + r[1] * r[1]);
	if (rl > 1e-4f) {
		r[0] /= rl;
		r[1] /= rl;
	}
	float u[3] = {r[1] * f[2] - r[2] * f[1], r[2] * f[0] - r[0] * f[2], r[0] * f[1] - r[1] * f[0]};
	if (u[0] * t[8] + u[1] * t[9] + u[2] * t[10] < 0) {
		u[0] = -u[0];
		u[1] = -u[1];
		u[2] = -u[2];
	}
	memcpy(t, f, 12);
	memcpy(t + 4, r, 12);
	memcpy(t + 8, u, 12);
	return p - pc;
}

// head_frame builds an orthonormal frame from bone rows (which carry some
// scale/skew): e0 = row 2, e1 = row 1 without its e0 part, e2 = e0 x e1.
// The calibration script builds the same frame.
static int head_frame(const float *r, float *e) {
	const float *a = r + 8, *b = r + 4;
	float la = sqrtf(a[0] * a[0] + a[1] * a[1] + a[2] * a[2]);
	if (la < 1e-4f)
		return 0;
	for (int j = 0; j < 3; j++)
		e[j] = a[j] / la;
	float d = b[0] * e[0] + b[1] * e[1] + b[2] * e[2];
	float u[3] = {b[0] - d * e[0], b[1] - d * e[1], b[2] - d * e[2]};
	float lu = sqrtf(u[0] * u[0] + u[1] * u[1] + u[2] * u[2]);
	if (lu < 1e-4f)
		return 0;
	for (int j = 0; j < 3; j++)
		e[3 + j] = u[j] / lu;
	e[6] = e[1] * e[5] - e[2] * e[4];
	e[7] = e[2] * e[3] - e[0] * e[5];
	e[8] = e[0] * e[4] - e[1] * e[3];
	return 1;
}

// shrink_bones scales the rotation rows of bones first..last to 0.001 of
// unit length in place, keeping positions. Idempotent, so head_frame can
// still use a shrunk head bone.
static void shrink_bones(float *bones, int first, int last) {
	for (int i = first; i <= last; i++)
		for (int k = 0; k < 3; k++) {
			float *row = bones + 16 * i + 4 * k;
			float l = sqrtf(row[0] * row[0] + row[1] * row[1] + row[2] * row[2]);
			if (l < 1e-6f)
				continue;
			for (int j = 0; j < 3; j++)
				row[j] *= 0.001f / l;
		}
}

// sink_bones moves the positions of bones first..last by d.
static void sink_bones(float *bones, int first, int last, const float *d) {
	for (int i = first; i <= last; i++)
		for (int k = 0; k < 3; k++)
			bones[16 * i + 12 + k] += d[k];
}


// head_delta returns in d the move from the head bone to the chest bone in
// arr's space: sunk there, what the head drags along (neck skin) stays
// inside the torso.
static int head_delta(const float *arr, int off, int n, float *d) {
	int h = bone_idx - off, c = sink_target() - off;
	if (h < 0 || h >= n || c < 0)
		return 0;
	for (int k = 0; k < 3; k++)
		d[k] = arr[16 * c + 12 + k] - arr[16 * h + 12 + k];
	float l = d[0] * d[0] + d[1] * d[1] + d[2] * d[2];
	return l > 5.f * 5.f && l < 100.f * 100.f;
}

// sink_face moves by dv the bones first..last of arr (n bones from index
// off) within hide_radius of the head bone and not more than hide_below
// under its joint; the others belong to clothes (collar, neck), which tear
// when moved.
static void sink_face(float *arr, int off, int first, int last, int n, const float *dv) {
	int h = bone_idx - off;
	if (h < 0 || h >= n)
		return;
	int nk = neck_bone - off; // up = neck to head
	if (nk < 0)
		return;
	const float *hp = arr + 16 * h + 12, *np = arr + 16 * nk + 12;
	float up[3] = {hp[0] - np[0], hp[1] - np[1], hp[2] - np[2]};
	float ul = sqrtf(up[0] * up[0] + up[1] * up[1] + up[2] * up[2]);
	if (ul < 1)
		return;
	for (int i = first < 0 ? 0 : first; i <= last && i < n; i++) {
		if (i == h)
			continue;
		const float *p = arr + 16 * i + 12;
		float dx = p[0] - hp[0], dy = p[1] - hp[1], dz = p[2] - hp[2];
		float d = sqrtf(dx * dx + dy * dy + dz * dz);
		float a = (dx * up[0] + dy * up[1] + dz * up[2]) / ul; // height above the head joint
		if (d < hide_radius && a > -hide_below)
			sink_bones(arr, i, i, dv);
	}
}

// sink_head moves the head bone itself (hair and anything else bound to
// it); the camera uses head_real instead.
static void sink_head(float *arr, int off, int n, const float *dv) {
	int h = bone_idx - off;
	if (h >= 0 && h < n)
		sink_bones(arr, h, h, dv);
}

// head_real is the player's head bone in world space before sinking, for
// the camera; head_real_at is when it was taken.
static float head_real[16];
static volatile DWORD head_real_at;
// set by the model pose hook for the pose call in progress on this thread
static __thread float hook_d[3], hook_h[3], hook_chest[3];
static __thread int hook_valid;
static volatile int parent_conv = -1; // see parent_apply; -1 = unknown, the head is not sunk
static void parent_apply(const float *P, int conv, const float *v, int point, float *out);

// save_head stores the world head bone of out (n bones from index off) as
// it was before the model pose hook moved it onto the chest.
static void save_head(const char *ctx, const float *out, int off, int n) {
	int h = bone_idx - off, c = sink_target() - off;
	if (h < 0 || h >= n || c < 0 || !hook_valid || parent_conv < 0)
		return;
	// the sunk head sits on the chest: real = chest - R d
	float rd[3];
	parent_apply((const float *)ctx, parent_conv, hook_d, 0, rd);
	const float *m = out + 16 * h, *ch = out + 16 * c + 12;
	memcpy(head_real, m, 12 * 4);
	for (int k = 0; k < 3; k++)
		head_real[12 + k] = ch[k] - rd[k];
	head_real_at = GetTickCount();
}

// parent_apply maps the model-space vector v (with the translation when
// point) to world space by the parent matrix P, conv 0 = row vectors
// (translation P[12..14]), 1 = column vectors (P[3], P[7], P[11]).
static void parent_apply(const float *P, int conv, const float *v, int point, float *out) {
	for (int j = 0; j < 3; j++)
		out[j] = conv == 0 ? v[0] * P[j] + v[1] * P[4 + j] + v[2] * P[8 + j] + (point ? P[12 + j] : 0)
				   : P[4 * j] * v[0] + P[4 * j + 1] * v[1] + P[4 * j + 2] * v[2] + (point ? P[4 * j + 3] : 0);
}

// find_conv sets parent_conv from where the parent matrix puts the model
// chest compared to the world chest.
static void find_conv(const char *ctx, const float *out, int off, int n) {
	int c = sink_target() - off;
	if (c < 0 || c >= n || !hook_valid)
		return;
	const float *w = out + 16 * c + 12;
	int best = -1;
	float bd = 5.f * 5.f;
	for (int conv = 0; conv < 2; conv++) {
		float p[3];
		parent_apply((const float *)ctx, conv, hook_chest, 1, p);
		float d = (p[0] - w[0]) * (p[0] - w[0]) + (p[1] - w[1]) * (p[1] - w[1]) + (p[2] - w[2]) * (p[2] - w[2]);
		if (d < bd) {
			bd = d;
			best = conv;
		}
	}
	if (best != parent_conv) {
		plog("parent matrix convention: %d", best);
		parent_conv = best;
	}
}

// head bones outside the face rig range (hair and face parts that move
// rigidly with the head)
static short hide_extra[32] = {505, 539, 546, 552, 553, 588};
static int hide_extra_n = 6;

// shrink_extra shrinks the hide_extra bones in arr, which holds n of the
// player's bones starting at index off.
static void shrink_extra(float *arr, int off, int n) {
	for (int k = 0; k < hide_extra_n; k++) {
		int i = hide_extra[k] - off;
		if (i >= 0 && i < n) {
			shrink_bones(arr, i, i);
		}
	}
}

// rotate_yaw turns the camera matrix's axes by a radians about world up.
static void rotate_yaw(float *t, float a) {
	float c = cosf(a), s = sinf(a);
	for (int r = 0; r < 3; r++) {
		float x = t[4 * r], y = t[4 * r + 1];
		t[4 * r] = x * c - y * s;
		t[4 * r + 1] = x * s + y * c;
	}
}

static volatile DWORD turn_at;   // last time the player's facing changed

// body_following tells whether Jin's body is turning (body follow catching
// up with the camera); in stance and while striking it stays put although
// the game keeps asking for rotations.
static int body_following(void);

// ini_path returns gotmod-fp.ini next to the game exe.
static int ini_path(char *path) {
	DWORD n = GetModuleFileNameA(NULL, path, MAX_PATH);
	while (n > 0 && path[n - 1] != '\\')
		n--;
	if (n == 0 || n + 16 > MAX_PATH)
		return 0;
	strcpy(path + n, "gotmod-fp.ini");
	return 1;
}

// load_ini reads the plugin's own settings from gotmod-fp.ini when the file
// changed (checked once a second); the script reads the others.
static void load_ini(void) {
	static DWORD last_check;
	static FILETIME stamp;
	DWORD now = GetTickCount();
	if (now - last_check < 1000 && last_check)
		return;
	last_check = now;
	char path[MAX_PATH];
	WIN32_FILE_ATTRIBUTE_DATA fa;
	if (!ini_path(path) || !GetFileAttributesExA(path, GetFileExInfoStandard, &fa))
		return;
	if (!CompareFileTime(&fa.ftLastWriteTime, &stamp))
		return;
	stamp = fa.ftLastWriteTime;
	FILE *f = fopen(path, "r");
	if (!f)
		return;
	char line[512];
	while (fgets(line, sizeof line, f)) {
		char *c = strchr(line, '#');
		if (c)
			*c = 0;
		char key[64], val[256];
		if (sscanf(line, " %63[a-z_0-9] = %255[^\n]", key, val) != 2)
			continue;
		double v = atof(val);
		if (!strcmp(key, "sink_bone"))
			sink_bone = (int)v;
		else if (!strcmp(key, "neck_bone"))
			neck_bone = (int)v;
		else if (!strcmp(key, "hide_radius"))
			hide_radius = (float)v;
		else if (!strcmp(key, "hide_below"))
			hide_below = (float)v;
		else if (!strcmp(key, "yaw_max"))
			yaw_max = (float)v * 3.14159265f / 180;
		else if (!strcmp(key, "yaw_angle_off"))
			yaw_angle_off = (int)v;
		else if (!strcmp(key, "yaw_angle_sign"))
			yaw_angle_sign = (float)v;
		else if (!strcmp(key, "aim_right"))
			aim_right = (float)v;
		else if (!strcmp(key, "aim_up"))
			aim_up = (float)v;
		else if (!strcmp(key, "aim_forward"))
			aim_fwd = (float)v;
		else if (!strcmp(key, "game_fov"))
			game_fov = (float)v;
		else if (!strcmp(key, "hide_extra_bones")) {
			int n = 0;
			for (char *p = strtok(val, ", \t\r"); p && n < 32; p = strtok(NULL, ", \t\r"))
				hide_extra[n++] = (short)atoi(p);
			hide_extra_n = n;
		}
	}
	fclose(f);
	plog("settings: sink_bone %d neck_bone %d hide_radius %.0f hide_below %.0f yaw_max %.0f yaw_angle_off %d sign %.0f, %d extra bones, aim offset %.0f %.0f %.0f, game_fov %.2f",
	     sink_bone, neck_bone, hide_radius, hide_below, yaw_max * 57.29578f, yaw_angle_off, yaw_angle_sign, hide_extra_n,
	     aim_right, aim_up, aim_fwd, game_fov);
}

void fp_set_transform(char *ent, const float *m, char *rdi, DWORD64 ret) {
	float t[16];
	memcpy(t, m, sizeof t);
	// cam_global is in the exe image and always mapped: read it directly,
	// this runs for every entity transform update
	DWORD64 cam = fp_enabled ? *(volatile DWORD64 *)cam_global : 0;
	if (cam && (char *)cam == ent)
		gameplay_cam = ret == driver_ret;
	if (cam && (char *)cam == ent && gameplay_cam) {
		last_driver = rdi;
		cam_yaw = atan2f(t[1], t[0]);
		DWORD64 tgt = 0, bones = 0;
		if (!safe_read(cam + 0x820, &tgt, 8) || !tgt)
			safe_read(cam + 0x808, &tgt, 8);
		int have_bones = safe_read(tgt + bones_off, &bones, 8) && bones;
		float h[3], ch[3], ef[2];
		int have_head = have_bones && safe_read(bones + (DWORD64)bone_idx * 0x40 + 0x30, h, sizeof h);
		// the head bone is sunk to hide what is bound to it: use its real place
		if (have_head && hide_first >= 0 && GetTickCount() - head_real_at < 500)
			memcpy(h, head_real + 12, sizeof h);
		// chest direction relative to the entity facing (stance twist)
		if (have_bones && safe_read(bones + (DWORD64)chest_idx * 0x40 + (DWORD64)chest_axis * 16, ch, sizeof ch) &&
		    safe_read(tgt + 0x150, ef, sizeof ef)) {
			float cy = atan2f(ch[1], ch[0]);
			chest_offset = wrap(cy - atan2f(ef[1], ef[0]));
			// the body is turning: body follow is catching up with the camera
			static float last_ent_yaw;
			float ey = atan2f(ef[1], ef[0]);
			if (fabsf(wrap(ey - last_ent_yaw)) > 0.003f)
				turn_at = GetTickCount();
			last_ent_yaw = ey;
			chest_yaw = cy;
		}
		// look-down limit tightens as the view turns away from the chest
		float side = fabsf(wrap(cam_yaw - chest_yaw)) / side_ref;
		float down = pitch_down + (pitch_down_side - pitch_down) * clampf(side, 0, 1);
		float over = clamp_pitch(t, down, pitch_up);
		// push the clamp back into the driver so there is no dead zone
		if (over != 0 && drv_angle_off >= 0) {
			float a;
			if (safe_read((DWORD64)rdi + drv_angle_off, &a, 4)) {
				a -= over * drv_angle_sign;
				SIZE_T w;
				WriteProcessMemory(GetCurrentProcess(), rdi + drv_angle_off, &a, 4, &w);
			}
		}
		load_ini();
		// look-sideways limit while the body does not turn with the camera
		// (stance, strikes, kills): past it you would see inside the collar
		if (yaw_max < 3.1f && have_bones && !body_following()) {
			float d = wrap(cam_yaw - chest_yaw);
			if (fabsf(d) > yaw_max) {
				float yo = d - (d > 0 ? yaw_max : -yaw_max);
				rotate_yaw(t, -yo);
				cam_yaw = wrap(cam_yaw - yo);
				float a;
				if (yaw_angle_off >= 0 && safe_read((DWORD64)rdi + yaw_angle_off, &a, 4)) {
					a -= yo * yaw_angle_sign;
					SIZE_T w;
					WriteProcessMemory(GetCurrentProcess(), rdi + yaw_angle_off, &a, 4, &w);
				}
			}
		}
		if (have_head) {
			player = (char *)tgt;
			float p[3];
			LARGE_INTEGER now, freq;
			QueryPerformanceCounter(&now);
			QueryPerformanceFrequency(&freq);
			if (safe_read(tgt + 0x120, p, sizeof p)) {
				double dt = (double)(now.QuadPart - last_t.QuadPart) / (double)freq.QuadPart;
				float mx = p[0] - last_pos[0], my = p[1] - last_pos[1];
				if (dt > 0 && dt < 0.5)
					player_moving = (mx * mx + my * my) / (dt * dt) > 40.0 * 40.0; // > 40 cm/s
				memcpy(last_pos, p, sizeof p);
				last_t = now;
			}
			// only trust a head within 20 m of where the game put the camera
			float dx = h[0] - t[12], dy = h[1] - t[13], dz = h[2] - t[14];
			if (dx * dx + dy * dy + dz * dz < 2000.f * 2000.f) {
				float pos[3] = {h[0] + t[0] * fwd_off, h[1] + t[1] * fwd_off, h[2] + t[2] * fwd_off + up_off};
				float r[12], e[9];
				if (eye_blend > 0 && safe_read(bones + (DWORD64)bone_idx * 0x40, r, sizeof r) && head_frame(r, e))
					for (int j = 0; j < 3; j++) {
						float eye = h[j] + e[j] * eye_local[0] + e[3 + j] * eye_local[1] + e[6 + j] * eye_local[2];
						pos[j] += (eye - pos[j]) * eye_blend;
					}
				// t rows: forward, left, up
				for (int j = 0; j < 3; j++)
					pos[j] += aim * (t[j] * aim_fwd - t[4 + j] * aim_right + t[8 + j] * aim_up);
				t[12] = pos[0];
				t[13] = pos[1];
				t[14] = pos[2];
			}
			player_bones = bones;
			// bones posed elsewhere (head, hair and hat attachments)
			if (hide_first >= 0) {
				shrink_bones((float *)bones, hide_first, hide_last < 19 ? hide_last : 19);
				shrink_extra((float *)bones, 0, player_n);
			}
		}
	}
	memcpy(ent + 0x100, t, sizeof t);
	memcpy(ent + 0x890, t, sizeof t);
	update_world(ent);
}

void fp_init(unsigned long long cam_global_addr, unsigned long long update_world_addr, unsigned long long drv_ret) {
	cam_global = cam_global_addr;
	update_world = (update_world_fn)update_world_addr;
	driver_ret = drv_ret;
}

void fp_chest_config(int idx, int axis, float down_side_deg, float side_ref_deg) {
	chest_idx = idx;
	chest_axis = axis;
	pitch_down_side = down_side_deg * 3.14159265f / 180;
	side_ref = side_ref_deg > 1 ? side_ref_deg * 3.14159265f / 180 : 1.2217f;
}

void fp_hide_config(int first, int last) {
	hide_first = first;
	hide_last = last;
}

void fp_eye_config(float x, float y, float z, float blend) {
	eye_local[0] = x;
	eye_local[1] = y;
	eye_local[2] = z;
	eye_blend = clampf(blend, 0, 1);
}

void fp_pitch_config(float down_deg, float up_deg, int angle_off, float sign) {
	pitch_down = down_deg * 3.14159265f / 180;
	pitch_up = up_deg * 3.14159265f / 180;
	drv_angle_off = angle_off;
	drv_angle_sign = sign;
}

unsigned long long fp_driver(void) { return (unsigned long long)last_driver; }

void fp_enable(int on) { InterlockedExchange(&fp_enabled, on ? 1 : 0); }

void fp_config(int boff, int idx, float fwd, float up) {
	bones_off = boff;
	bone_idx = idx;
	fwd_off = fwd;
	up_off = up;
}

// Body yaw follows the camera: the game's SetTargetRotation(entity, quat, r8)
// (exe+93df50) is detoured here; for the player the yaw is clamped to within
// idle_max of the camera yaw (move_max while moving).
typedef void (*set_rot_fn)(char *ent, const float *q, void *r8);
static set_rot_fn set_rot_orig; // trampoline: relocated prologue + jump back
static volatile LONG body_enabled;
static float idle_max = 1.2217f; // 70 degrees
static float move_max = 0;
static float turn_speed = 0; // rad/s, 0 = instant
static float body_yaw;       // last yaw we applied
static LARGE_INTEGER body_t;

static int body_following(void) {
	return body_enabled && fp_enabled && GetTickCount() - turn_at < 150;
}

void fp_set_rotation(char *ent, const float *q, void *r8) {
	if (body_enabled && fp_enabled && gameplay_cam && ent == player && fabsf(q[0]) + fabsf(q[1]) < 0.05f) {
		float body = 2 * atan2f(q[2], q[3]);
		float lim = player_moving ? move_max : idle_max;
		// standing: limits are centred on the chest; moving: on the entity,
		// which is the direction Jin moves and attacks in
		float off = player_moving ? 0 : chest_offset;
		float diff = wrap(body + off - cam_yaw);
		if (fabsf(diff) > lim) {
			float yaw = cam_yaw + (diff > 0 ? lim : -lim) - off;
			if (turn_speed > 0) {
				// turn from where we left the body towards the target at turn_speed
				LARGE_INTEGER now, freq;
				QueryPerformanceCounter(&now);
				QueryPerformanceFrequency(&freq);
				float dt = (float)((double)(now.QuadPart - body_t.QuadPart) / (double)freq.QuadPart);
				body_t = now;
				float from = (dt > 0 && dt < 0.25f) ? body_yaw : body;
				float d = wrap(yaw - from), step = turn_speed * (dt < 0.25f ? dt : 0.25f);
				yaw = fabsf(d) <= step ? yaw : from + (d > 0 ? step : -step);
			}
			body_yaw = yaw;
			float nq[4] = {0, 0, sinf(yaw / 2), cosf(yaw / 2)};
			set_rot_orig(ent, nq, r8);
			return;
		}
		body_yaw = body;
	}
	set_rot_orig(ent, q, r8);
}

void fp_body_enable(int on) { InterlockedExchange(&body_enabled, on ? 1 : 0); }

void fp_body_config(float idle_deg, float move_deg, float speed_deg) {
	idle_max = idle_deg * 3.14159265f / 180;
	move_max = move_deg * 3.14159265f / 180;
	turn_speed = speed_deg * 3.14159265f / 180;
}

// FOV and near clip for the camera in first person. SetFov(cam, vfov rad)
// is exe+7ec260, SetNearClip(cam, cm) is exe+7ec360; both are set by the
// camera driver every frame.
typedef void (*set_float_fn)(char *cam, float v);
static set_float_fn set_fov_orig, set_near_orig;
static float fov_h; // horizontal degrees, 0 = game value
static float near_cm;

static int is_fp_camera(char *cam) { return fp_enabled && gameplay_cam && cam == *(char *volatile *)cam_global; }

// The game changes the FOV all the time (aiming a bow zooms in, sprinting
// widens). Those changes are kept as a ratio to its normal FOV, the value
// it requests most often, learned with a decaying histogram (half-life
// about 3 minutes at 60 fps).
#define FOV_BIN 0.25f // degrees
#define FOV_BINS 600  // up to 150 degrees vertical
static float fov_hist[FOV_BINS];
static float fov_ref; // learned normal vertical FOV, degrees; 0 = not yet
static float aim_h;   // horizontal degrees at the strongest zoom, 0 = the game's
// strongest zoom (tan ratio to fov_ref): a fully drawn long bow, or a
// stronger zoom once seen
static float zoom_min = 0.28f;

static float learn_fov_ref(float vdeg) {
	int b = (int)(vdeg / FOV_BIN);
	if (b < 0 || b >= FOV_BINS)
		return fov_ref;
	int best = 0;
	for (int i = 0; i < FOV_BINS; i++) {
		fov_hist[i] *= 0.99994f;
		if (fov_hist[i] > fov_hist[best])
			best = i;
	}
	fov_hist[b] += 1;
	if (fov_hist[b] > fov_hist[best])
		best = b;
	if (fov_hist[best] < 30) // about half a second of frames
		return fov_ref;
	float ref = (best + 0.5f) * FOV_BIN;
	if (fabsf(ref - fov_ref) >= 0.5f)
		plog("fov: game's normal vertical fov %.2f deg", ref);
	return fov_ref = ref;
}

// fov_tan returns tan(horizontal FOV / 2) for the camera: widening by the
// game is a ratio on top of fov_h; zooming in blends from fov_h to aim_h
// (or the game's own value) by how far it is towards zoom_min.
static float fov_tan(float vfov, float aspect, float ref) {
	float t = tanf(fov_h * 3.14159265f / 360);
	if (ref <= 0)
		return t;
	float k = tanf(vfov / 2) / tanf(ref * 3.14159265f / 360);
	if (k >= 1)
		return t * k;
	if (k < zoom_min * 0.98f) {
		zoom_min = k;
		plog("fov: strongest zoom %.3f", k);
	}
	float full = aim_h > 0 ? tanf(aim_h * 3.14159265f / 360) : tanf(ref * 3.14159265f / 360) * aspect * zoom_min;
	float z = logf(k) / logf(zoom_min);
	if (z > 1)
		z = 1;
	return expf(logf(t) + (logf(full) - logf(t)) * z);
}

void fp_set_fov(char *cam, float vfov) {
	if (is_fp_camera(cam)) {
		float aspect = *(float *)(cam + 0x67c);
		// learning it is fooled by stances held for a while (a throwable
		// drawn: 50 degrees, walking backwards: 64), so it is a setting
		float ref = game_fov > 0 ? game_fov : learn_fov_ref(vfov * 180 / 3.14159265f);
		// aiming a bow narrows the FOV to about 0.73 of normal (tan ratio);
		// a drawn throwable or blowgun holds 0.80, walking about 0.95.
		// aim eases towards its target in about 0.1 s.
		if (ref > 0) {
			float k = tanf(vfov / 2) / tanf(ref * 3.14159265f / 360);
			float target = clampf((0.79f - k) / 0.03f, 0, 1);
			static LARGE_INTEGER last;
			LARGE_INTEGER now, freq;
			QueryPerformanceCounter(&now);
			QueryPerformanceFrequency(&freq);
			float dt = (float)((double)(now.QuadPart - last.QuadPart) / (double)freq.QuadPart);
			last = now;
			aim = dt > 0 && dt < 0.25f ? aim + (target - aim) * (1 - expf(-dt / 0.04f)) : target;
		}
		if (fov_h > 0 && aspect > 0.1f) {
			float t = fov_tan(vfov, aspect, ref);
			if (t > 11.43f) // 170 degrees horizontal
				t = 11.43f;
			vfov = 2 * atanf(t / aspect);
		}
	}
	set_fov_orig(cam, vfov);
}

void fp_set_near(char *cam, float clip) {
	if (near_cm > 0 && is_fp_camera(cam))
		clip = near_cm;
	set_near_orig(cam, clip);
}

// The game's pose function (exe+b2e750, ctx in rcx) writes a character's
// world-space bones to [ctx+0x98], [ctx+0xf8] of them; its call of
// exe+edf5b0 computes the model-space pose they are derived from (see
// gm_hook). It is detoured here to finish hiding the player's head.
typedef unsigned long long (*pose_fn)(char *ctx, void *a, void *b, void *c);
static pose_fn pose_orig;

// pose_ctx is the pose call in progress on this thread, for hooks inside it.
static __thread char *pose_ctx;

// player_range returns whether ctx poses part of the player's head bones
// and that part as indices into ctx's arrays.
static int player_range(char *ctx, int *first, int *last) {
	DWORD64 out = *(DWORD64 *)(ctx + 0x98), pb = player_bones;
	int n = *(int *)(ctx + 0xf8);
	if (!out || !pb || hide_first < 0 || !fp_enabled || !gameplay_cam || n <= 0)
		return 0;
	if (out < pb || (out - pb) % 0x40 || (out - pb) / 0x40 >= (DWORD64)player_n)
		return 0;
	int off = (int)((out - pb) / 0x40);
	*first = hide_first - off < 0 ? 0 : hide_first - off;
	*last = hide_last - off < n - 1 ? hide_last - off : n - 1;
	return *first <= *last;
}

unsigned long long fp_pose(char *ctx, void *a, void *b, void *c) {
	char *outer = pose_ctx;
	pose_ctx = ctx;
	hook_valid = 0;
	unsigned long long r = pose_orig(ctx, a, b, c);
	pose_ctx = outer;
	DWORD64 out = *(DWORD64 *)(ctx + 0x98), pb = player_bones;
	int n = *(int *)(ctx + 0xf8);
	if (!out || !pb || hide_first < 0 || !fp_enabled || !gameplay_cam || n <= 0)
		return r;
	// player_n: bones in the player's array, from the call that writes it
	// from the start
	if (out == pb)
		player_n = n;
	if (out < pb || (out - pb) % 0x40 || (out - pb) / 0x40 >= (DWORD64)player_n)
		return r;
	int off = (int)((out - pb) / 0x40);
	shrink_extra((float *)out, off, n);
	if (*(float **)(ctx + 0xa8))
		shrink_extra(*(float **)(ctx + 0xa8), off, n);
	if (off > hide_last)
		return r;
	int first = hide_first - off < 0 ? 0 : hide_first - off;
	int last = hide_last - off < n - 1 ? hide_last - off : n - 1;
	if (first <= last) {
		// world bones come from the model pose the hook already moved
		shrink_bones((float *)out + 16 * first, 0, last - first);
		find_conv(ctx, (float *)out, off, n);
		save_head(ctx, (float *)out, off, n);
		// model-space pose kept by the character, unless a copy of the
		// hook's
		float *model = *(float **)(ctx + 0xa8);
		if (model) {
			shrink_bones(model + 16 * first, 0, last - first);
			int h = bone_idx - off;
			float dv[3];
			if (!(hook_valid && h >= 0 && h < n && !memcmp(model + 16 * h + 12, hook_h, 12)) &&
			    head_delta(model, off, n, dv)) {
				sink_face(model, off, first, last, n, dv);
				if (parent_conv >= 0)
					sink_head(model, off, n, dv);
			}
		}
	}
	return r;
}

void fp_set_pose_trampoline(void *t) { pose_orig = (pose_fn)t; }

void fp_set_trampolines(void *set_rot, void *set_fov, void *set_near) {
	if (set_rot)
		set_rot_orig = (set_rot_fn)set_rot;
	if (set_fov)
		set_fov_orig = (set_float_fn)set_fov;
	if (set_near)
		set_near_orig = (set_float_fn)set_near;
}

void fp_view_config(float fov_deg, float clip, float aim_deg) {
	fov_h = fov_deg;
	aim_h = aim_deg;
	near_cm = clip;
}

// Hooks installed by the host (plugin.h).
static const struct gm_hook hooks[] = {
	// the pose function's call (exe+b2e877 in 1053.8.1212.1408) to
	// exe+edf5b0(out, src, count), which computes
	// the model-space pose: hiding there, before the game derives world
	// bones and skinning data from it, hides the head everywhere
	{GM_HOOK_CALL, "e8 ?? ?? ?? ?? 48 8b 8b 80 00 00 00 48 8b bc 24 a8 00 00 00", 5, "model pose"},
};

int gm_hooks(const struct gm_hook **out) {
	*out = hooks;
	return sizeof hooks / sizeof hooks[0];
}

typedef unsigned long long (*fn4)(unsigned long long, unsigned long long, unsigned long long, unsigned long long);

unsigned long long gm_hook(int i, unsigned long long a, unsigned long long b, unsigned long long c, unsigned long long d,
			   void *orig) {
	unsigned long long r = ((fn4)orig)(a, b, c, d);
	// the model pose for the player's pose call in progress: rcx is its
	// output, indexed like the pose call's bones
	int first, last;
	if (i == 0 && a && pose_ctx && player_range(pose_ctx, &first, &last)) {
		shrink_bones((float *)a, first, last);
		int off = (int)((*(DWORD64 *)(pose_ctx + 0x98) - player_bones) / 0x40), n = *(int *)(pose_ctx + 0xf8);
		float *m = (float *)a, dv[3];
		int h = bone_idx - off;
		if (head_delta(m, off, n, dv)) {
			memcpy(hook_chest, m + 16 * (sink_target() - off) + 12, 12);
			sink_face(m, off, first, last, n, dv);
			if (parent_conv >= 0)
				sink_head(m, off, n, dv);
			memcpy(hook_d, dv, 12);
			memcpy(hook_h, m + 16 * h + 12, 12);
			hook_valid = 1;
		}
	}
	if (i == 0 && a && pose_ctx && player_bones && hide_first >= 0 && fp_enabled && gameplay_cam) {
		DWORD64 out = *(DWORD64 *)(pose_ctx + 0x98), pb = player_bones;
		if (out >= pb && (out - pb) % 0x40 == 0 && (out - pb) / 0x40 < (DWORD64)player_n)
			shrink_extra((float *)a, (int)((out - pb) / 0x40), *(int *)(pose_ctx + 0xf8));
	}
	return r;
}
