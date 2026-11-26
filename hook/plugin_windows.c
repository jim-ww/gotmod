// Host side of the first-person plugin (gotmod-fp.dll, native/fpcam.c).
//
// The detours always point at the entries here, which forward to the
// plugin when one is loaded and behave like the original game functions
// otherwise. Every game thread inside the plugin is counted, so a reload
// can wait until none is left before unloading it. Settings are kept here
// and replayed into each newly loaded plugin.
#include <windows.h>
#include <string.h>

#include "native/fp_hook.h"

typedef void (*set_transform_fn)(char *ent, const float *m, char *rdi, DWORD64 ret);
typedef void (*set_rot_fn)(char *ent, const float *q, void *r8);
typedef void (*set_float_fn)(char *cam, float v);
typedef unsigned long long (*pose_fn)(char *ctx, void *a, void *b, void *c);
typedef void (*update_world_fn)(char *ent);

struct plugin {
	HMODULE mod;
	set_transform_fn set_transform;
	set_rot_fn set_rotation;
	set_float_fn set_fov, set_near;
	pose_fn pose;
	void (*init)(unsigned long long, unsigned long long, unsigned long long);
	void (*set_trampolines)(void *, void *, void *);
	void (*set_pose_trampoline)(void *);
	void (*config)(int, int, float, float);
	void (*view_config)(float, float);
	void (*pitch_config)(float, float, int, float);
	void (*chest_config)(int, int, float, float);
	void (*eye_config)(float, float, float, float);
	void (*hide_config)(int, int);
	void (*body_config)(float, float, float);
	void (*enable)(int);
	void (*body_enable)(int);
	unsigned long long (*driver)(void);
	void (*pose_stats)(long *, long *, long *, long *);
	// optional: hooks the plugin wants (see native/fp_hook.h)
	int (*hooks)(const struct fp_hook **);
	unsigned long long (*hook)(int, unsigned long long, unsigned long long, unsigned long long, unsigned long long, void *);
};

static struct plugin loaded;
static struct plugin *volatile cur; // NULL while unloaded or reloading
static volatile LONG inflight;      // game threads inside the plugin

// Settings, replayed on load.
static struct {
	int init;
	unsigned long long cam_global, update_world, driver_ret;
	void *rot_tramp, *fov_tramp, *near_tramp, *pose_tramp;
	int have_config, boff, idx;
	float fwd, up;
	int have_view;
	float fov, clip;
	int have_pitch, angle_off;
	float down, up_deg, sign;
	int have_chest, chest_idx, chest_axis;
	float down_side, side_ref;
	int have_eye;
	float ex, ey, ez, blend;
	int have_hide, hide_first, hide_last;
	int have_body;
	float idle, move, speed;
	int enabled, body_enabled;
} st;

static struct plugin *enter(void) {
	InterlockedIncrement(&inflight);
	return cur;
}

static void leave(void) { InterlockedDecrement(&inflight); }

// Hook entries.

void host_set_transform(char *ent, const float *m, char *rdi, DWORD64 ret) {
	struct plugin *p = enter();
	if (p) {
		p->set_transform(ent, m, rdi, ret);
	} else {
		// the original: store the matrix and update the world transform
		memcpy(ent + 0x100, m, 64);
		memcpy(ent + 0x890, m, 64);
		((update_world_fn)st.update_world)(ent);
	}
	leave();
}

// host_transform_stub passes rdi (the camera driver when called from it)
// and the return address as 3rd and 4th arguments.
__asm__(".globl host_transform_stub\n"
	"host_transform_stub:\n"
	"\tmov %rdi, %r8\n"
	"\tmov (%rsp), %r9\n"
	"\tjmp host_set_transform\n");
void host_transform_stub(void);

static void host_set_rotation(char *ent, const float *q, void *r8) {
	struct plugin *p = enter();
	if (p)
		p->set_rotation(ent, q, r8);
	else
		((set_rot_fn)st.rot_tramp)(ent, q, r8);
	leave();
}

static void host_set_fov(char *cam, float v) {
	struct plugin *p = enter();
	if (p)
		p->set_fov(cam, v);
	else
		((set_float_fn)st.fov_tramp)(cam, v);
	leave();
}

static void host_set_near(char *cam, float v) {
	struct plugin *p = enter();
	if (p)
		p->set_near(cam, v);
	else
		((set_float_fn)st.near_tramp)(cam, v);
	leave();
}

static unsigned long long host_pose(char *ctx, void *a, void *b, void *c) {
	struct plugin *p = enter();
	unsigned long long r = p ? p->pose(ctx, a, b, c) : ((pose_fn)st.pose_tramp)(ctx, a, b, c);
	leave();
	return r;
}

// Generic hook slots for plugin hooks: slot k forwards to the plugin's
// fp_hook(gen_index[k], ...) or calls gen_orig[k].
typedef unsigned long long (*gen_fn)(unsigned long long, unsigned long long, unsigned long long, unsigned long long);
#define NGEN 8
static void *gen_orig[NGEN];
static int gen_index[NGEN];

#define GEN(k)                                                                                                   \
	static unsigned long long host_gen##k(unsigned long long a, unsigned long long b, unsigned long long c,   \
					      unsigned long long d) {                                            \
		struct plugin *p = enter();                                                                      \
		unsigned long long r =                                                                           \
		    p && p->hook ? p->hook(gen_index[k], a, b, c, d, gen_orig[k]) : ((gen_fn)gen_orig[k])(a, b, c, d); \
		leave();                                                                                         \
		return r;                                                                                        \
	}
GEN(0)
GEN(1)
GEN(2)
GEN(3)
GEN(4)
GEN(5)
GEN(6)
GEN(7)
static void *const gen_entries[NGEN] = {host_gen0, host_gen1, host_gen2, host_gen3,
					host_gen4, host_gen5, host_gen6, host_gen7};

void *gen_entry(int k) { return k >= 0 && k < NGEN ? gen_entries[k] : NULL; }

// gen_set sets slot k's original and the plugin's index for it; called
// before the slot's patch is written.
void gen_set(int k, void *orig, int index) {
	gen_orig[k] = orig;
	gen_index[k] = index;
	MemoryBarrier();
}

// plugin_hook returns hook i of the loaded plugin, or 0 past the end.
int plugin_hook(int i, int *kind, unsigned int *rva, int *len, unsigned char *orig, const char **name) {
	const struct fp_hook *hs;
	if (!cur || !cur->hooks)
		return 0;
	int n = cur->hooks(&hs);
	if (i < 0 || i >= n)
		return 0;
	*kind = hs[i].kind;
	*rva = hs[i].rva;
	*len = hs[i].len;
	memcpy(orig, hs[i].orig, sizeof hs[i].orig);
	*name = hs[i].name;
	return 1;
}

// alloc_near allocates a page within 1 GB of addr, for thunks reached by
// rel32 jumps and calls.
void *alloc_near(unsigned long long addr) {
	SYSTEM_INFO si;
	GetSystemInfo(&si);
	unsigned long long g = si.dwAllocationGranularity;
	for (unsigned long long d = g; d < (1ull << 30); d += g)
		for (int sign = -1; sign <= 1; sign += 2) {
			unsigned long long a = ((addr + sign * (long long)d) / g) * g;
			void *p = VirtualAlloc((void *)a, 4096, MEM_COMMIT | MEM_RESERVE, PAGE_EXECUTE_READWRITE);
			if (p)
				return p;
		}
	return NULL;
}

void *fp_entry(void) { return (void *)host_transform_stub; }
void *fp_body_entry(void) { return (void *)host_set_rotation; }
void *fp_fov_entry(void) { return (void *)host_set_fov; }
void *fp_near_entry(void) { return (void *)host_set_near; }
void *fp_pose_entry(void) { return (void *)host_pose; }

// Settings: stored, then forwarded to the plugin if one is loaded.

static void replay(struct plugin *p) {
	if (st.init)
		p->init(st.cam_global, st.update_world, st.driver_ret);
	p->set_trampolines(st.rot_tramp, st.fov_tramp, st.near_tramp);
	if (st.pose_tramp)
		p->set_pose_trampoline(st.pose_tramp);
	if (st.have_config)
		p->config(st.boff, st.idx, st.fwd, st.up);
	if (st.have_view)
		p->view_config(st.fov, st.clip);
	if (st.have_pitch)
		p->pitch_config(st.down, st.up_deg, st.angle_off, st.sign);
	if (st.have_chest)
		p->chest_config(st.chest_idx, st.chest_axis, st.down_side, st.side_ref);
	if (st.have_eye)
		p->eye_config(st.ex, st.ey, st.ez, st.blend);
	if (st.have_hide)
		p->hide_config(st.hide_first, st.hide_last);
	if (st.have_body)
		p->body_config(st.idle, st.move, st.speed);
	p->enable(st.enabled);
	p->body_enable(st.body_enabled);
}

void fp_init(unsigned long long cam_global, unsigned long long update_world, unsigned long long driver_ret) {
	st.init = 1;
	st.cam_global = cam_global;
	st.update_world = update_world;
	st.driver_ret = driver_ret;
	if (cur)
		cur->init(cam_global, update_world, driver_ret);
}

void fp_set_trampolines(void *set_rot, void *set_fov, void *set_near) {
	if (set_rot)
		st.rot_tramp = set_rot;
	if (set_fov)
		st.fov_tramp = set_fov;
	if (set_near)
		st.near_tramp = set_near;
	if (cur)
		cur->set_trampolines(set_rot, set_fov, set_near);
}

void fp_set_pose_trampoline(void *t) {
	st.pose_tramp = t;
	if (cur)
		cur->set_pose_trampoline(t);
}

void fp_config(int boff, int idx, float fwd, float up) {
	st.have_config = 1;
	st.boff = boff;
	st.idx = idx;
	st.fwd = fwd;
	st.up = up;
	if (cur)
		cur->config(boff, idx, fwd, up);
}

void fp_view_config(float fov, float clip) {
	st.have_view = 1;
	st.fov = fov;
	st.clip = clip;
	if (cur)
		cur->view_config(fov, clip);
}

void fp_pitch_config(float down, float up, int angle_off, float sign) {
	st.have_pitch = 1;
	st.down = down;
	st.up_deg = up;
	st.angle_off = angle_off;
	st.sign = sign;
	if (cur)
		cur->pitch_config(down, up, angle_off, sign);
}

void fp_chest_config(int idx, int axis, float down_side, float side_ref) {
	st.have_chest = 1;
	st.chest_idx = idx;
	st.chest_axis = axis;
	st.down_side = down_side;
	st.side_ref = side_ref;
	if (cur)
		cur->chest_config(idx, axis, down_side, side_ref);
}

void fp_eye_config(float x, float y, float z, float blend) {
	st.have_eye = 1;
	st.ex = x;
	st.ey = y;
	st.ez = z;
	st.blend = blend;
	if (cur)
		cur->eye_config(x, y, z, blend);
}

void fp_hide_config(int first, int last) {
	st.have_hide = 1;
	st.hide_first = first;
	st.hide_last = last;
	if (cur)
		cur->hide_config(first, last);
}

void fp_body_config(float idle, float move, float speed) {
	st.have_body = 1;
	st.idle = idle;
	st.move = move;
	st.speed = speed;
	if (cur)
		cur->body_config(idle, move, speed);
}

void fp_enable(int on) {
	st.enabled = on;
	if (cur)
		cur->enable(on);
}

void fp_body_enable(int on) {
	st.body_enabled = on;
	if (cur)
		cur->body_enable(on);
}

unsigned long long fp_driver(void) { return cur ? cur->driver() : 0; }

void fp_pose_stats(long *calls, long *hits, long *model, long *attach) {
	*calls = *hits = *model = *attach = 0;
	if (cur)
		cur->pose_stats(calls, hits, model, attach);
}

// make_tramp copies a relocatable prologue to executable memory followed by
// a jump back to target+n, giving a callable "original function".
void *make_tramp(unsigned long long target, const unsigned char *prologue, int n) {
	unsigned char *tr = VirtualAlloc(NULL, 64, MEM_COMMIT | MEM_RESERVE, PAGE_EXECUTE_READWRITE);
	if (!tr)
		return NULL;
	memcpy(tr, prologue, n);
	unsigned char jmp[6] = {0xff, 0x25, 0, 0, 0, 0}; // jmp [rip+0]
	memcpy(tr + n, jmp, 6);
	unsigned long long back = target + n;
	memcpy(tr + n + 6, &back, 8);
	FlushInstructionCache(GetCurrentProcess(), tr, 64);
	return tr;
}

// plugin_unload detaches the plugin and waits up to 2 s for game threads
// to leave it. Returns 0 on success, -1 if threads stayed inside (the
// plugin is then kept loaded but detached).
int plugin_unload(void) {
	if (!cur && !loaded.mod)
		return 0;
	cur = NULL;
	MemoryBarrier();
	for (int i = 0; i < 2000 && inflight > 0; i++)
		Sleep(1);
	if (inflight > 0)
		return -1;
	FreeLibrary(loaded.mod);
	memset(&loaded, 0, sizeof loaded);
	return 0;
}

#define SYM(field, name)                                                  \
	if (!(*(FARPROC *)&p.field = GetProcAddress(m, name))) {           \
		FreeLibrary(m);                                            \
		return name;                                               \
	}

// plugin_load loads a plugin copy and attaches it. Returns NULL or the
// name of what failed.
const char *plugin_load(const wchar_t *path) {
	HMODULE m = LoadLibraryW(path);
	if (!m)
		return "LoadLibrary";
	struct plugin p = {m};
	SYM(set_transform, "fp_set_transform")
	SYM(set_rotation, "fp_set_rotation")
	SYM(set_fov, "fp_set_fov")
	SYM(set_near, "fp_set_near")
	SYM(pose, "fp_pose")
	SYM(init, "fp_init")
	SYM(set_trampolines, "fp_set_trampolines")
	SYM(set_pose_trampoline, "fp_set_pose_trampoline")
	SYM(config, "fp_config")
	SYM(view_config, "fp_view_config")
	SYM(pitch_config, "fp_pitch_config")
	SYM(chest_config, "fp_chest_config")
	SYM(eye_config, "fp_eye_config")
	SYM(hide_config, "fp_hide_config")
	SYM(body_config, "fp_body_config")
	SYM(enable, "fp_enable")
	SYM(body_enable, "fp_body_enable")
	SYM(driver, "fp_driver")
	SYM(pose_stats, "fp_pose_stats")
	*(FARPROC *)&p.hooks = GetProcAddress(m, "fp_hooks");
	*(FARPROC *)&p.hook = GetProcAddress(m, "fp_hook");
	if (!p.hooks || !p.hook)
		p.hooks = NULL, p.hook = NULL;
	loaded = p;
	replay(&loaded);
	MemoryBarrier();
	cur = &loaded;
	return NULL;
}
