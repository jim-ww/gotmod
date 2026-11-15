// First-person camera: replaces the game's SetTransform(entity, matrix)
// (exe+7ec160). For the camera entity it keeps the rotation and moves the
// position to the followed character's head bone.
#include <windows.h>
#include <string.h>

typedef void (*update_world_fn)(char *ent);

static update_world_fn update_world; // exe+7ed500, tail of the original
static DWORD64 cam_global;            // exe+1edbe48: pointer to camera entity
static volatile LONG fp_enabled;
static int bones_off = 0x278; // character -> world bone matrices
static int bone_idx = 18;     // head joint
static float fwd_off = 10;    // cm along camera forward
static float up_off = 4;      // cm world up

static int safe_read(DWORD64 addr, void *out, SIZE_T n) {
	SIZE_T got = 0;
	return addr && ReadProcessMemory(GetCurrentProcess(), (void *)addr, out, n, &got) && got == n;
}

void fp_set_transform(char *ent, const float *m) {
	float t[16];
	memcpy(t, m, sizeof t);
	// cam_global is in the exe image and always mapped: read it directly,
	// this runs for every entity transform update
	DWORD64 cam = fp_enabled ? *(volatile DWORD64 *)cam_global : 0;
	if (cam && (char *)cam == ent) {
		DWORD64 tgt = 0, bones = 0;
		float h[3];
		if (!safe_read(cam + 0x820, &tgt, 8) || !tgt)
			safe_read(cam + 0x808, &tgt, 8);
		if (safe_read(tgt + bones_off, &bones, 8) && safe_read(bones + (DWORD64)bone_idx * 0x40 + 0x30, h, sizeof h)) {
			float dx = h[0] - t[12], dy = h[1] - t[13], dz = h[2] - t[14];
			// only trust a head within 20 m of where the game put the camera
			if (dx * dx + dy * dy + dz * dz < 2000.f * 2000.f) {
				t[12] = h[0] + t[0] * fwd_off;
				t[13] = h[1] + t[1] * fwd_off;
				t[14] = h[2] + t[2] * fwd_off + up_off;
			}
		}
	}
	memcpy(ent + 0x100, t, sizeof t);
	memcpy(ent + 0x890, t, sizeof t);
	update_world(ent);
}

void fp_init(unsigned long long cam_global_addr, unsigned long long update_world_addr) {
	cam_global = cam_global_addr;
	update_world = (update_world_fn)update_world_addr;
}

void fp_enable(int on) { InterlockedExchange(&fp_enabled, on ? 1 : 0); }

void fp_config(int boff, int idx, float fwd, float up) {
	bones_off = boff;
	bone_idx = idx;
	fwd_off = fwd;
	up_off = up;
}

void *fp_entry(void) { return (void *)fp_set_transform; }
