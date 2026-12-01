// Host side of the plugins (gotmod-*.dll, native/plugin.h).
//
// Each hooked site jumps to a cell, "jmp [rip+0]; dq target", near it.
// The cell's target is the plugin's function while the plugin is live and
// the original code otherwise, so a reload or removal switches it with one
// 8-byte store and no thread ever sees a half-written jump. Plugin copies
// are never unloaded: a thread may still be running in an old one.
#include <windows.h>
#include <string.h>

#include "native/plugin.h"

// A loaded plugin copy.
struct copy {
	HMODULE mod;
	int (*hooks)(const struct gm_hook **);
	void (*init)(int);
	void (*present)(void *, void *);
	void (*resize)(void *);
	void (*unload)(void);
};
#define NCOPY 256
static struct copy copies[NCOPY];
static int ncopy;

// The live copy of each plugin slot. present and resize calls are
// counted, so a copy is only told to unload when none is inside them.
#define NPLUG 16
static struct copy *volatile live[NPLUG];
static volatile LONG inflight[NPLUG];

// plugin_open loads a plugin file. Returns its copy index, -1 if it cannot
// be loaded, or -2 - its API version if that is not GM_API.
int plugin_open(const wchar_t *path) {
	if (ncopy >= NCOPY)
		return -1;
	HMODULE m = LoadLibraryW(path);
	if (!m)
		return -1;
	const int *api = (const int *)(void *)GetProcAddress(m, "gm_api");
	if (!api || *api != GM_API) {
		int v = api ? *api : 0;
		FreeLibrary(m); // nothing of it has run but DllMain
		return -2 - v;
	}
	struct copy *c = &copies[ncopy];
	c->mod = m;
	*(FARPROC *)&c->hooks = GetProcAddress(m, "gm_hooks");
	*(FARPROC *)&c->init = GetProcAddress(m, "gm_init");
	*(FARPROC *)&c->present = GetProcAddress(m, "gm_present");
	*(FARPROC *)&c->resize = GetProcAddress(m, "gm_resize");
	*(FARPROC *)&c->unload = GetProcAddress(m, "gm_unload");
	return ncopy++;
}

// plugin_hooks returns copy c's hook table and its length.
int plugin_hooks(int c, struct gm_hook **out) {
	*out = NULL;
	if (c < 0 || c >= ncopy || !copies[c].hooks)
		return 0;
	const struct gm_hook *hs;
	int n = copies[c].hooks(&hs);
	*out = (struct gm_hook *)hs;
	return n > 0 ? n : 0;
}

void plugin_init(int c, int ok) {
	if (c >= 0 && c < ncopy && copies[c].init)
		copies[c].init(ok);
}

// plugin_activate makes copy c (-1: none) the live one of slot s and tells
// the previous one to unload. Returns 0, or -1 if a thread stayed inside
// the previous copy's present/resize for 2 s (it is then not told).
int plugin_activate(int s, int c) {
	if (s < 0 || s >= NPLUG)
		return -1;
	struct copy *old = live[s];
	live[s] = NULL;
	MemoryBarrier();
	for (int i = 0; i < 2000 && inflight[s] > 0; i++)
		Sleep(1);
	int r = 0;
	if (inflight[s] > 0)
		r = -1;
	else if (old && old->unload)
		old->unload();
	if (c >= 0 && c < ncopy) {
		MemoryBarrier();
		live[s] = &copies[c];
	}
	return r;
}

// plugins_present and plugins_resize forward the swap chain hooks
// (present_windows.c) to every live plugin.
void plugins_present(void *sc, void *queue) {
	for (int s = 0; s < NPLUG; s++) {
		InterlockedIncrement(&inflight[s]);
		struct copy *p = live[s];
		if (p && p->present)
			p->present(sc, queue);
		InterlockedDecrement(&inflight[s]);
	}
}

void plugins_resize(void *sc) {
	for (int s = 0; s < NPLUG; s++) {
		InterlockedIncrement(&inflight[s]);
		struct copy *p = live[s];
		if (p && p->resize)
			p->resize(sc);
		InterlockedDecrement(&inflight[s]);
	}
}

// alloc_near allocates a page within 1 GB of addr, for cells reached by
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

// Cells: 16 bytes each, starting 2 bytes into the slot so the target
// quadword at +6 is 8-byte aligned and stored atomically.
#define CELLS_PER_PAGE (4096 / 16)
struct cell_page {
	unsigned char *page;
	int used;
};
static struct cell_page pages[64];
static int npages;

void *cell_alloc(unsigned long long site) {
	struct cell_page *pg = NULL;
	for (int i = 0; i < npages && !pg; i++) {
		long long d = (long long)(pages[i].page - (unsigned char *)site);
		if (pages[i].used < CELLS_PER_PAGE && d > -(1ll << 30) && d < (1ll << 30))
			pg = &pages[i];
	}
	if (!pg) {
		if (npages >= 64)
			return NULL;
		unsigned char *p = alloc_near(site);
		if (!p)
			return NULL;
		pg = &pages[npages++];
		pg->page = p;
		pg->used = 0;
	}
	unsigned char *c = pg->page + 16 * pg->used++ + 2;
	static const unsigned char jmp[6] = {0xff, 0x25, 0, 0, 0, 0}; // jmp [rip+0]
	memcpy(c, jmp, 6);
	memset(c + 6, 0, 8);
	FlushInstructionCache(GetCurrentProcess(), c, 14);
	return c;
}

void cell_set(void *cell, void *target) {
	InterlockedExchangePointer((void *volatile *)((unsigned char *)cell + 6), target);
}

// make_tramp copies a relocatable prologue to executable memory followed by
// a jump back to target+n, giving a callable "original function".
void *make_tramp(unsigned long long target, const unsigned char *prologue, int n) {
	unsigned char *tr = VirtualAlloc(NULL, 128, MEM_COMMIT | MEM_RESERVE, PAGE_EXECUTE_READWRITE);
	if (!tr)
		return NULL;
	memcpy(tr, prologue, n);
	unsigned char jmp[6] = {0xff, 0x25, 0, 0, 0, 0}; // jmp [rip+0]
	memcpy(tr + n, jmp, 6);
	unsigned long long back = target + n;
	memcpy(tr + n + 6, &back, 8);
	FlushInstructionCache(GetCurrentProcess(), tr, 128);
	return tr;
}
