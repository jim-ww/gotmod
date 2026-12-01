// Plugin API. A plugin is a gotmod-*.dll next to the game exe. The host
// (version.dll) loads it, installs the hooks it lists, and on F10 loads a
// changed file again: the new copy takes over the hooks and the old copy
// stays mapped (never unloaded), so game threads still inside it finish
// safely. Exports, all optional except gm_api:
//
//	const int gm_api = GM_API
//	    the API version the plugin was built for; the host loads only
//	    plugins of its own version
//	int gm_hooks(const struct gm_hook **out)
//	    the plugin's hooks and addresses; returns their count
//	void gm_init(int ok)
//	    after the hooks' fields are filled in, before the hooks go live;
//	    ok = 0 when a GM_REQUIRED entry was not found (no hook goes live)
//	void gm_present(IDXGISwapChain *sc, ID3D12CommandQueue *queue)
//	    on the render thread before each frame is presented; queue is the
//	    game's direct queue, or NULL until one is seen
//	void gm_resize(IDXGISwapChain *sc)
//	    before the swap chain's buffers are resized: release references to them
//	void gm_unload(void)
//	    when a newer copy took over or the file was removed. No thread is in
//	    gm_present or gm_resize then, but hooks may still be finishing: do
//	    not free what they use.
#ifndef GM_PLUGIN_H
#define GM_PLUGIN_H

// GM_API changes whenever host and plugins stop fitting together.
#define GM_API 2

enum {
	// Replace a function's first len bytes (whole instructions, none
	// rip-relative, at least 5) with a jump to fn. *orig gets a callable
	// copy of the original. fn is entered with every register and the
	// stack as the caller left them, so any signature works.
	GM_HOOK_DETOUR = 1,
	// Redirect a 5-byte "call rel32" to fn; *orig gets the call's target.
	GM_HOOK_CALL = 2,
	// Only find an address (see off and rel_end).
	GM_ADDR = 3,
};

enum {
	GM_REQUIRED = 1, // if not found, none of the plugin's hooks go live
};

// The site is where pattern ("e8 ?? ?? ?? ?? 48 8b", ?? = any byte)
// matches, which must be exactly once in the exe's code. For
// GM_HOOK_DETOUR its first len bytes must be fixed.
struct gm_hook {
	const char *name; // for the log, and @name in probes
	const char *pattern;
	int kind;
	int len;      // GM_HOOK_DETOUR: bytes replaced
	int off;      // the address is match + off, or with rel_end:
	int rel_end;  // > 0: the target of the rel32 at match + off, relative to match + rel_end
	int flags;
	void *fn;                 // hooks: the replacement
	void **orig;              // hooks: receives the original
	unsigned long long *addr; // receives the address (site or found address), may be NULL
};

#endif
