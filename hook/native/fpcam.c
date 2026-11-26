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
#include <string.h>

#include "fp_hook.h"

// plog appends a line to gotmod-hook.log next to the game exe (debug).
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
static volatile float chest_offset; // chest yaw - entity yaw
static volatile float chest_yaw;
// eye point in the head frame (see head_frame); eye_blend 0 = offset along the view
// (fwd_off/up_off), 1 = fixed to the head, so head swings can't sweep the
// skull over the camera
static float eye_local[3];
static float eye_blend;

// bones hide_first..hide_last (the head and its face rig) get their
// rotation rows shrunk right after the game poses them (fp_pose), before
// skinning, collapsing the head mesh; hide_first < 0 = off
static int hide_first = -1, hide_last = -1;
static volatile DWORD64 player_bones; // bone array of the followed character
static volatile float head_pos[3];    // its head bone, from the camera path
static volatile float player_pos[3];  // its position (entity +0x120)
static volatile LONG rooted_calls, rooted_hidden; // other skeletons rooted at the player
static volatile int rooted_n;
static volatile int player_n = 656;
static volatile LONG model_pose_hits; // model pose hook calls for the player
static volatile LONG model_pose_calls; // all model pose hook calls (debug)
static volatile unsigned long long model_pose_sample[3]; // last rcx, rdx, r8 (debug)
static float *volatile player_model; // model-space pose of the player's head part
static volatile int model_first, model_last, model_off;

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

// check_rewrites logs, about once a second, which hidden bones were
// rewritten since the pose hook shrank them (debug).
static void check_rewrites(DWORD64 bones) {
	static DWORD last_log;
	DWORD now = GetTickCount();
	if (now - last_log < 1000 || hide_first < 0)
		return;
	last_log = now;
	char list[600];
	int k = 0, count = 0;
	for (int pass = 0; pass < 2; pass++) {
		float *arr = pass == 0 ? (float *)bones : player_model;
		int lo = pass == 0 ? hide_first : model_first, hi = pass == 0 ? hide_last : model_last;
		int base = pass == 0 ? 0 : model_off;
		if (!arr)
			continue;
		count = 0;
		k = 0;
		for (int i = lo; i <= hi; i++) {
			float *row = arr + 16 * i;
			if (row[0] * row[0] + row[1] * row[1] + row[2] * row[2] > 1e-4f) {
				if (count < 60 && k < (int)sizeof list - 8)
					k += snprintf(list + k, sizeof list - k, " %d", base + i);
				count++;
			}
		}
		list[k] = 0;
		plog("%s: %d of %d hidden bones rewritten:%s", pass == 0 ? "world" : "model", count, hi - lo + 1, list);
	}
	plog("other skeletons rooted at the player: %ld calls/s, last %d bones, %ld bones hidden/s; model pose hook hits %ld/s",
	     InterlockedExchange(&rooted_calls, 0), rooted_n, InterlockedExchange(&rooted_hidden, 0),
	     InterlockedExchange(&model_pose_hits, 0));
	plog("model pose hook: %ld calls/s, last rcx=%llx rdx=%llx r8=%llx; player model %p (off %d, %d..%d)",
	     InterlockedExchange(&model_pose_calls, 0), model_pose_sample[0], model_pose_sample[1], model_pose_sample[2],
	     (void *)player_model, model_off, model_first, model_last);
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
		// chest direction relative to the entity facing (stance twist)
		if (have_bones && safe_read(bones + (DWORD64)chest_idx * 0x40 + (DWORD64)chest_axis * 16, ch, sizeof ch) &&
		    safe_read(tgt + 0x150, ef, sizeof ef)) {
			float cy = atan2f(ch[1], ch[0]);
			chest_offset = wrap(cy - atan2f(ef[1], ef[0]));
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
		if (have_head) {
			player = (char *)tgt;
			float p[3];
			LARGE_INTEGER now, freq;
			QueryPerformanceCounter(&now);
			QueryPerformanceFrequency(&freq);
			if (safe_read(tgt + 0x120, p, sizeof p)) {
				player_pos[0] = p[0];
				player_pos[1] = p[1];
				player_pos[2] = p[2];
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
				t[12] = pos[0];
				t[13] = pos[1];
				t[14] = pos[2];
			}
			check_rewrites(bones);
			player_bones = bones;
			head_pos[0] = h[0];
			head_pos[1] = h[1];
			head_pos[2] = h[2];
			// bones posed elsewhere (head, hair and hat attachments)
			if (hide_first >= 0)
				shrink_bones((float *)bones, hide_first, hide_last < 19 ? hide_last : 19);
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

void fp_set_fov(char *cam, float vfov) {
	if (fov_h > 0 && is_fp_camera(cam)) {
		float aspect = *(float *)(cam + 0x67c);
		if (aspect > 0.1f)
			vfov = 2 * atanf(tanf(fov_h * 3.14159265f / 360) / aspect);
	}
	set_fov_orig(cam, vfov);
}

void fp_set_near(char *cam, float clip) {
	if (near_cm > 0 && is_fp_camera(cam))
		clip = near_cm;
	set_near_orig(cam, clip);
}

// The game's pose function (exe+b2e750, ctx in rcx) writes a character's
// world-space bones to [ctx+0x98], [ctx+0xf8] of them. It is detoured
// here to hide the player's head right after.
typedef unsigned long long (*pose_fn)(char *ctx, void *a, void *b, void *c);
static pose_fn pose_orig;

static volatile LONG pose_calls, pose_hits, pose_model, pose_attach;

// fp_pose hides the part of first..last that this call wrote; the output
// may start partway into the player's bone array (the face rig).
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
	unsigned long long r = pose_orig(ctx, a, b, c);
	pose_ctx = outer;
	InterlockedIncrement(&pose_calls);
	DWORD64 out = *(DWORD64 *)(ctx + 0x98), pb = player_bones;
	int n = *(int *)(ctx + 0xf8);
	if (!out || !pb || hide_first < 0 || !fp_enabled || !gameplay_cam || n <= 0)
		return r;
	// player_n: bones in the player's array, from the call that writes it
	// from the start
	if (out == pb)
		player_n = n;
	if (out < pb || (out - pb) % 0x40 || (out - pb) / 0x40 >= (DWORD64)player_n) {
		// a separate skeleton rooted at the player's head (mask, hair):
		// hide all of it. The root matrix is ctx+0..0x40, position at +0x30.
		const float *root = (const float *)(ctx + 0x30);
		float px = root[0] - player_pos[0], py = root[1] - player_pos[1], pz = root[2] - player_pos[2];
		if (px * px + py * py + pz * pz < 30.f * 30.f) {
			// another skeleton of the player (head model, clothes): hide
			// its bones near the head
			float *w = (float *)out, *model = *(float **)(ctx + 0xa8);
			InterlockedIncrement(&rooted_calls);
			rooted_n = n;
			for (int i = 0; i < n; i++) {
				float *t = w + 16 * i + 12;
				float dx = t[0] - head_pos[0], dy = t[1] - head_pos[1], dz = t[2] - head_pos[2];
				if (dx * dx + dy * dy + dz * dz < 20.f * 20.f && dz > -8) {
					InterlockedIncrement(&rooted_hidden);
					shrink_bones(w, i, i);
					if (model)
						shrink_bones(model, i, i);
				}
			}
			return r;
		}
		float dx = root[0] - head_pos[0], dy = root[1] - head_pos[1], dz = root[2] - head_pos[2];
		if (dx * dx + dy * dy + dz * dz < 25.f * 25.f) {
			InterlockedIncrement(&pose_attach);
			shrink_bones((float *)out, 0, n - 1);
			float *model = *(float **)(ctx + 0xa8);
			if (model)
				shrink_bones(model, 0, n - 1);
		}
		return r;
	}
	int off = (int)((out - pb) / 0x40);
	if (off > hide_last)
		return r;
	InterlockedIncrement(&pose_hits);
	int first = hide_first - off < 0 ? 0 : hide_first - off;
	int last = hide_last - off < n - 1 ? hide_last - off : n - 1;
	if (first <= last) {
		shrink_bones((float *)out + 16 * first, 0, last - first);
		// model-space pose kept by the character (likely what is skinned)
		float *model = *(float **)(ctx + 0xa8);
		if (model) {
			InterlockedIncrement(&pose_model);
			shrink_bones(model + 16 * first, 0, last - first);
			player_model = model;
			model_first = first;
			model_last = last;
			model_off = off;
		}
	}
	return r;
}

// fp_pose_stats returns pose calls, calls that hit the player's head,
// those with a model-space buffer and skeletons attached to the head since
// the last query.
void fp_pose_stats(long *calls, long *hits, long *model, long *attach) {
	*attach = InterlockedExchange(&pose_attach, 0);
	*calls = InterlockedExchange(&pose_calls, 0);
	*hits = InterlockedExchange(&pose_hits, 0);
	*model = InterlockedExchange(&pose_model, 0);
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

void fp_view_config(float fov_deg, float clip) {
	fov_h = fov_deg;
	near_cm = clip;
}

// Hooks installed by the host (fp_hook.h).
static const struct fp_hook hooks[] = {
	// the pose function's call that computes the model-space pose,
	// call exe+edf5b0(out, src, count): shrinking there, before the game
	// derives world bones and skinning data from it, hides the head
	// everywhere
	{FP_HOOK_CALL, 0xb2e877, 5, {0xe8, 0x34, 0x0d, 0x3b, 0x00}, "model pose"},
};

int fp_hooks(const struct fp_hook **out) {
	*out = hooks;
	return sizeof hooks / sizeof hooks[0];
}

typedef unsigned long long (*fn4)(unsigned long long, unsigned long long, unsigned long long, unsigned long long);

unsigned long long fp_hook(int i, unsigned long long a, unsigned long long b, unsigned long long c, unsigned long long d,
			   void *orig) {
	unsigned long long r = ((fn4)orig)(a, b, c, d);
	if (i == 0) {
		InterlockedIncrement(&model_pose_calls);
		model_pose_sample[0] = a;
		model_pose_sample[1] = b;
		model_pose_sample[2] = c;
	}
	// the model pose for the player's pose call in progress: rcx is its
	// output, indexed like the pose call's bones
	int first, last;
	if (i == 0 && a && pose_ctx && player_range(pose_ctx, &first, &last)) {
		InterlockedIncrement(&model_pose_hits);
		shrink_bones((float *)a, first, last);
	}
	return r;
}
