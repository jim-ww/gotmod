// First-person plugin (gotmod-fp.dll). The host (version.dll) installs the
// hooks listed in hooks[] (see plugin.h); settings are in gotmod-fp.ini,
// re-read when the file changes; keys are polled once per frame.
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

// Only the plugin API is exported.
#define EXPORT __declspec(dllexport)
EXPORT const int gm_api = GM_API;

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

// Game addresses, filled in by the host (see hooks).
static unsigned long long update_world; // UpdateWorld(entity), the tail of SetTransform
static unsigned long long cam_global;   // pointer to the camera entity
static unsigned long long driver_ret;   // return address of the camera driver's SetTransform call
typedef void (*update_world_fn)(char *ent);

static volatile LONG fp_enabled;
static int bones_off = 0x278; // character -> world bone matrices
static int bone_idx = 18;     // head joint
static float fwd_off = 14;    // cm along camera forward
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
static float pitch_down = 1.0471976f, pitch_up = 1.3962634f; // 60, 80 degrees
static int drv_angle_off = 100; // byte offset of the pitch angle in the driver, -1 = render clamp only
static float drv_angle_sign = -1;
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
static int yaw_angle_off = 104;   // byte offset of the driver's yaw angle (radians), -1 = clamp the view only
static float yaw_angle_sign = 1;

// More settings from gotmod-fp.ini (see load_ini).
static volatile LONG body_enabled = 1; // body follow (End toggles it with debug = 1)
static float idle_max = 1.2217f;       // 70 degrees
static float move_max = 0;
static float turn_speed = 6.2831853f; // rad/s, 0 = instant
static float fov_h = 130;             // horizontal degrees, 0 = game value
static float near_cm = 2;
static float aim_h;                    // horizontal degrees at the strongest zoom, 0 = the game's
static int kill_body_free = 1;         // let the game turn Jin during stealth kills
static int kill_state_off = 0x14b, kill_state_val = 4; // player state byte marking a stealth kill
static volatile int kill_paused;       // body follow paused: a stealth kill is on
static int debug;

static int sink_target(void) { return sink_bone >= 0 ? sink_bone : chest_idx; }
static volatile float chest_offset; // chest yaw - entity yaw
static volatile float chest_yaw;
// eye point in the head frame (see head_frame); eye_blend 0 = offset along the view
// (fwd_off/up_off), 1 = fixed to the head, so head swings can't sweep the
// skull over the camera
static float eye_local[3] = {12.1f, -2.1f, -6.5f};
static float eye_blend = 1;

// Head hiding: bones hide_first..hide_last (the head and its face rig) are
// hidden right after the game poses them, before skinning. Linear-skinned
// meshes collapse when their bones are shrunk; dual-quaternion skinned ones
// (face, hair) ignore scale, so those bones are also moved into the chest.
// hide_first < 0 = off.
static int hide_first = 18, hide_last = 499;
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

#define DEG (3.14159265f / 180)

// load_ini reads gotmod-fp.ini when it changed (checked once a second).
// enabled only applies to the first read: F6 toggles until the next start.
static void load_ini(void) {
	static DWORD last_check;
	static FILETIME stamp;
	static int first = 1;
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
	int hide_head = 1, hide_a = 18, hide_b = 499;
	float side_deg = 35;
	char line[512];
	while (fgets(line, sizeof line, f)) {
		char *c = strchr(line, '#');
		if (c)
			*c = 0;
		char key[64], val[256];
		if (sscanf(line, " %63[a-z_0-9] = %255[^\n]", key, val) != 2)
			continue;
		float v = (float)atof(val);
		int i = (int)v;
		if (!strcmp(key, "enabled")) {
			if (first)
				InterlockedExchange(&fp_enabled, i != 0);
		} else if (!strcmp(key, "fov"))
			fov_h = v;
		else if (!strcmp(key, "aim_fov"))
			aim_h = v;
		else if (!strcmp(key, "game_fov"))
			game_fov = v;
		else if (!strcmp(key, "near"))
			near_cm = v;
		else if (!strcmp(key, "aim_right"))
			aim_right = v;
		else if (!strcmp(key, "aim_up"))
			aim_up = v;
		else if (!strcmp(key, "aim_forward"))
			aim_fwd = v;
		else if (!strcmp(key, "eye_blend"))
			eye_blend = clampf(v, 0, 1);
		else if (!strcmp(key, "eye_x"))
			eye_local[0] = v;
		else if (!strcmp(key, "eye_y"))
			eye_local[1] = v;
		else if (!strcmp(key, "eye_z"))
			eye_local[2] = v;
		else if (!strcmp(key, "forward"))
			fwd_off = v;
		else if (!strcmp(key, "up"))
			up_off = v;
		else if (!strcmp(key, "body_idle_max"))
			idle_max = v * DEG;
		else if (!strcmp(key, "body_move_max"))
			move_max = v * DEG;
		else if (!strcmp(key, "body_turn_speed"))
			turn_speed = v * DEG;
		else if (!strcmp(key, "kill_body_free"))
			kill_body_free = i;
		else if (!strcmp(key, "kill_state_off"))
			kill_state_off = i;
		else if (!strcmp(key, "kill_state_val"))
			kill_state_val = i;
		else if (!strcmp(key, "pitch_down"))
			pitch_down = v * DEG;
		else if (!strcmp(key, "pitch_up"))
			pitch_up = v * DEG;
		else if (!strcmp(key, "pitch_down_side"))
			side_deg = v;
		else if (!strcmp(key, "pitch_angle_off"))
			drv_angle_off = i;
		else if (!strcmp(key, "pitch_angle_sign"))
			drv_angle_sign = v;
		else if (!strcmp(key, "yaw_max"))
			yaw_max = v * DEG;
		else if (!strcmp(key, "yaw_angle_off"))
			yaw_angle_off = i;
		else if (!strcmp(key, "yaw_angle_sign"))
			yaw_angle_sign = v;
		else if (!strcmp(key, "hide_head"))
			hide_head = i;
		else if (!strcmp(key, "hide_first_bone"))
			hide_a = i;
		else if (!strcmp(key, "hide_last_bone"))
			hide_b = i;
		else if (!strcmp(key, "hide_radius"))
			hide_radius = v;
		else if (!strcmp(key, "hide_below"))
			hide_below = v;
		else if (!strcmp(key, "head_bone"))
			bone_idx = i;
		else if (!strcmp(key, "chest_bone"))
			chest_idx = i;
		else if (!strcmp(key, "chest_axis"))
			chest_axis = i;
		else if (!strcmp(key, "neck_bone"))
			neck_bone = i;
		else if (!strcmp(key, "sink_bone"))
			sink_bone = i;
		else if (!strcmp(key, "debug"))
			debug = i;
		else if (!strcmp(key, "hide_extra_bones")) {
			int n = 0;
			for (char *p = strtok(val, ", \t\r"); p && n < 32; p = strtok(NULL, ", \t\r"))
				hide_extra[n++] = (short)atoi(p);
			hide_extra_n = n;
		}
	}
	fclose(f);
	hide_first = hide_head ? hide_a : -1;
	hide_last = hide_b;
	pitch_down_side = side_deg * DEG;
	// the look-down limit tightens towards pitch_down_side as the view turns
	// as far from the chest as the body may lag behind it
	side_ref = idle_max > DEG ? idle_max : 70 * DEG;
	if (first)
		plog("enabled %ld, fov %.0f, near %.0f", fp_enabled, fov_h, near_cm);
	else
		plog("settings reloaded");
	first = 0;
}

// ini_set writes key = value into gotmod-fp.ini, keeping the other lines
// and the comment; the file is replaced atomically.
static void ini_set(const char *key, double v) {
	char path[MAX_PATH], tmp[MAX_PATH + 4];
	if (!ini_path(path))
		return;
	snprintf(tmp, sizeof tmp, "%s.tmp", path);
	FILE *in = fopen(path, "r"), *out = fopen(tmp, "w");
	if (!out) {
		if (in)
			fclose(in);
		return;
	}
	int done = 0;
	char line[512];
	while (in && fgets(line, sizeof line, in)) {
		char k[64];
		if (!done && sscanf(line, " %63[a-z_0-9] =", k) == 1 && !strcmp(k, key)) {
			char kv[128];
			snprintf(kv, sizeof kv, "%s = %g", key, v);
			char *c = strchr(line, '#');
			if (c)
				fprintf(out, "%-18s %s", kv, c);
			else
				fprintf(out, "%s\n", kv);
			done = 1;
			continue;
		}
		fputs(line, out);
	}
	if (!done)
		fprintf(out, "%s = %g\n", key, v);
	if (in)
		fclose(in);
	if (fclose(out) == 0)
		MoveFileExA(tmp, path, MOVEFILE_REPLACE_EXISTING);
}

// calibrate stores where the camera sits now (the view-direction offset)
// in the head bone's frame and fixes the camera there (Home). Stand still
// and look straight ahead.
static void calibrate(void) {
	DWORD64 cam = 0, bones = 0;
	float m[16], t[3];
	char *p = player;
	if (!fp_enabled || !p || !safe_read(cam_global, &cam, 8) || !cam || !safe_read((DWORD64)p + bones_off, &bones, 8) ||
	    !bones || !safe_read(bones + (DWORD64)bone_idx * 0x40, m, sizeof m) || !safe_read(cam + 0x100, t, sizeof t)) {
		plog("calibrate: first person is off or there is no head bone");
		return;
	}
	float e[9];
	if (!head_frame(m, e)) {
		plog("calibrate: bad head bone");
		return;
	}
	float d[3] = {t[0] * fwd_off, t[1] * fwd_off, t[2] * fwd_off + up_off};
	static const char *const keys[3] = {"eye_x", "eye_y", "eye_z"};
	for (int k = 0; k < 3; k++) {
		eye_local[k] = roundf((d[0] * e[3 * k] + d[1] * e[3 * k + 1] + d[2] * e[3 * k + 2]) * 10) / 10;
		ini_set(keys[k], eye_local[k]);
	}
	eye_blend = 1;
	ini_set("eye_blend", 1);
	plog("eye at %g %g %g in the head frame", eye_local[0], eye_local[1], eye_local[2]);
}

// poll_keys handles the hotkeys, at most every 15 ms from whichever game
// thread gets there first.
static void poll_keys(void) {
	static volatile LONG last;
	static int prev[256];
	LONG now = (LONG)GetTickCount(), l = last;
	if ((DWORD)(now - l) < 15 || InterlockedCompareExchange(&last, now, l) != l)
		return;
	static const int keys[] = {VK_F6, VK_PRIOR, VK_NEXT, VK_INSERT, VK_DELETE, VK_HOME, VK_END};
	for (size_t i = 0; i < sizeof keys / sizeof keys[0]; i++) {
		int k = keys[i], down = (GetAsyncKeyState(k) & 0x8000) != 0;
		int pressed = down && !prev[k];
		prev[k] = down;
		if (!pressed)
			continue;
		switch (k) {
		case VK_F6:
			InterlockedExchange(&fp_enabled, !fp_enabled);
			plog("enabled %ld", fp_enabled);
			break;
		case VK_PRIOR:
		case VK_NEXT:
			fov_h = clampf(fov_h + (k == VK_PRIOR ? 5 : -5), 0, 150);
			ini_set("fov", fov_h);
			plog("fov %.0f", fov_h);
			break;
		case VK_INSERT:
		case VK_DELETE:
			near_cm = clampf(near_cm + (k == VK_INSERT ? 2 : -2), 0, 60);
			ini_set("near", near_cm);
			plog("near %.0f", near_cm);
			break;
		case VK_HOME:
			calibrate();
			break;
		case VK_END:
			if (debug) {
				InterlockedExchange(&body_enabled, !body_enabled);
				plog("body follow %ld", body_enabled);
			}
			break;
		}
	}
}

void fp_set_transform(char *ent, const float *m, char *rdi, DWORD64 ret) {
	float t[16];
	memcpy(t, m, sizeof t);
	// cam_global is in the exe image and always mapped: read it directly,
	// this runs for every entity transform update
	DWORD64 cam = *(volatile DWORD64 *)cam_global;
	if (cam && (char *)cam == ent) {
		gameplay_cam = ret == driver_ret;
		poll_keys();
		load_ini();
	}
	if (!fp_enabled)
		cam = 0;
	if (cam && (char *)cam == ent && gameplay_cam) {
		cam_yaw = atan2f(t[1], t[0]);
		DWORD64 tgt = 0, bones = 0;
		if (!safe_read(cam + 0x820, &tgt, 8) || !tgt)
			safe_read(cam + 0x808, &tgt, 8);
		int have_bones = safe_read(tgt + bones_off, &bones, 8) && bones;
		// body follow pauses during stealth kills so the game keeps Jin
		// aligned with the victim
		unsigned char ks = 0;
		int kill = kill_body_free && safe_read(tgt + kill_state_off, &ks, 1) && ks == kill_state_val;
		if (kill != kill_paused) {
			kill_paused = kill;
			if (debug)
				plog("body follow paused %d", kill);
		}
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
	((update_world_fn)update_world)(ent);
}

// Body yaw follows the camera: the game's SetTargetRotation(entity, quat, r8)
// (exe+93df50) is detoured here; for the player the yaw is clamped to within
// idle_max of the camera yaw (move_max while moving).
typedef void (*set_rot_fn)(char *ent, const float *q, void *r8);
static set_rot_fn set_rot_orig; // trampoline: relocated prologue + jump back
static float body_yaw;       // last yaw we applied
static LARGE_INTEGER body_t;

static int body_following(void) {
	return body_enabled && fp_enabled && GetTickCount() - turn_at < 150;
}

void fp_set_rotation(char *ent, const float *q, void *r8) {
	if (body_enabled && fp_enabled && gameplay_cam && !kill_paused && ent == player && fabsf(q[0]) + fabsf(q[1]) < 0.05f) {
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


// FOV and near clip for the camera in first person. SetFov(cam, vfov rad)
// is exe+7ec260, SetNearClip(cam, cm) is exe+7ec360; both are set by the
// camera driver every frame.
typedef void (*set_float_fn)(char *cam, float v);
static set_float_fn set_fov_orig, set_near_orig;

static int is_fp_camera(char *cam) { return fp_enabled && gameplay_cam && cam == *(char *volatile *)cam_global; }

// The game changes the FOV all the time (aiming a bow zooms in, sprinting
// widens). Those changes are kept as a ratio to its normal FOV, the value
// it requests most often, learned with a decaying histogram (half-life
// about 3 minutes at 60 fps).
#define FOV_BIN 0.25f // degrees
#define FOV_BINS 600  // up to 150 degrees vertical
static float fov_hist[FOV_BINS];
static float fov_ref; // learned normal vertical FOV, degrees; 0 = not yet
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

// model_pose is the pose function's call (exe+b2e877) to
// exe+edf5b0(out, src, count), which computes the model-space pose: hiding
// there, before the game derives world bones and skinning data from it,
// hides the head everywhere.
typedef unsigned long long (*fn4)(unsigned long long, unsigned long long, unsigned long long, unsigned long long);
static fn4 model_pose_orig;

static unsigned long long model_pose(unsigned long long a, unsigned long long b, unsigned long long c, unsigned long long d) {
	unsigned long long r = model_pose_orig(a, b, c, d);
	// the model pose for the player's pose call in progress: rcx is its
	// output, indexed like the pose call's bones
	int first, last;
	if (a && pose_ctx && player_range(pose_ctx, &first, &last)) {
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
	if (a && pose_ctx && player_bones && hide_first >= 0 && fp_enabled && gameplay_cam) {
		DWORD64 out = *(DWORD64 *)(pose_ctx + 0x98), pb = player_bones;
		if (out >= pb && (out - pb) % 0x40 == 0 && (out - pb) / 0x40 < (DWORD64)player_n)
			shrink_extra((float *)a, (int)((out - pb) / 0x40), *(int *)(pose_ctx + 0xf8));
	}
	return r;
}

// fp_transform_stub enters fp_set_transform with rdi (the camera driver
// when called from it) and the return address as 3rd and 4th arguments.
__asm__(".globl fp_transform_stub\n"
	"fp_transform_stub:\n"
	"\tmov %rdi, %r8\n"
	"\tmov (%rsp), %r9\n"
	"\tjmp fp_set_transform\n");
void fp_transform_stub(void);

// Hooks and addresses for the host (plugin.h); RVAs in 1053.8.1212.1408.
// Without the required ones nothing is hooked; without the others there is
// no body follow, FOV, near clip or head hiding.
static const struct gm_hook hooks[] = {
    // SetTransform(entity, matrix), exe+7ec160: replaced by fp_set_transform
    {"setTransform", "0f 10 02 0f 11 81 00 01 00 00 0f 10 4a 10 0f 11 89 10 01 00 00", GM_HOOK_DETOUR, 10, 0, 0,
     GM_REQUIRED, fp_transform_stub, NULL, NULL},
    // UpdateWorld(entity), SetTransform's tail, exe+7ed500
    {"updateWorld",
     "48 8b c4 53 48 81 ec 10 01 00 00 0f 29 70 e8 0f 29 78 d8 44 0f 29 40 c8 44 0f 29 48 b8 44 0f 29 50 a8 44 0f 29 58 98 "
     "48 8b 05 ?? ?? ?? ?? 48 33 c4 48 89 84 24 a0 00 00 00 48 8b 81 30 07 00 00",
     GM_ADDR, 0, 0, 0, GM_REQUIRED, NULL, NULL, &update_world},
    // pointer to the camera entity, exe+1edbe48
    {"camGlobal", "48 8b 1d ?? ?? ?? ?? 88 15 ?? ?? ?? ?? 48 85 db", GM_ADDR, 0, 3, 7, GM_REQUIRED, NULL, NULL, &cam_global},
    // return address of the camera driver's SetTransform call, exe+674381
    {"driverRet", "e8 ?? ?? ?? ?? f3 44 0f 5e 87 e0 05 00 00 41 0f 28 c0", GM_ADDR, 0, 5, 0, GM_REQUIRED, NULL, NULL,
     &driver_ret},
    // SetTargetRotation(character, quat, r8), exe+93df50: body follow
    {"setTargetRot", "48 89 5c 24 08 57 48 83 ec 70 80 b9 48 01 00 00 01", GM_HOOK_DETOUR, 5, 0, 0, 0, fp_set_rotation,
     (void **)&set_rot_orig, NULL},
    // SetFov(camera, vfov radians), exe+7ec260
    {"setFov", "40 53 48 83 ec 20 0f 2e 89 70 06 00 00 48 8b d9", GM_HOOK_DETOUR, 6, 0, 0, 0, fp_set_fov,
     (void **)&set_fov_orig, NULL},
    // SetNearClip(camera, cm), exe+7ec360
    {"setNearClip", "40 53 48 83 ec 20 48 8b 01 48 8b d9 f3 0f 11 89 64 06 00 00", GM_HOOK_DETOUR, 6, 0, 0, 0, fp_set_near,
     (void **)&set_near_orig, NULL},
    // writes a character's world-space bones, exe+b2e750: head hiding
    {"pose", "48 8b c4 53 41 54 48 81 ec b8 00 00 00 48 89 68 18", GM_HOOK_DETOUR, 6, 0, 0, 0, fp_pose, (void **)&pose_orig,
     NULL},
    {"modelPose", "e8 ?? ?? ?? ?? 48 8b 8b 80 00 00 00 48 8b bc 24 a8 00 00 00", GM_HOOK_CALL, 5, 0, 0, 0, model_pose,
     (void **)&model_pose_orig, NULL},
};

EXPORT int gm_hooks(const struct gm_hook **out) {
	*out = hooks;
	return sizeof hooks / sizeof hooks[0];
}

EXPORT void gm_init(int ok) {
	load_ini();
	if (!ok) {
		InterlockedExchange(&fp_enabled, 0);
		plog("game code not found: first person is off");
	}
}
