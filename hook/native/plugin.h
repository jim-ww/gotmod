// Plugin API. A plugin is a gotmod-*.dll next to the game exe; the host
// (version.dll) loads it, reloads it on F10 when the file changed, and
// calls these optional exports:
//
//	void gm_init(unsigned long long (*addr)(const char *name))
//	    right after loading; addr returns a game address found by pattern
//	    (the names in gotmod/sig/game.go), 0 if not found
//	int gm_hooks(const struct gm_hook **out)
//	    hooks to install; returns their count
//	unsigned long long gm_hook(int index, rcx, rdx, r8, r9, void *original)
//	    called instead of hooked code while the plugin is loaded (the
//	    original runs otherwise). Only the four integer register arguments
//	    are passed on, so hooked functions must take at most four integer
//	    or pointer arguments.
//	void gm_present(IDXGISwapChain *sc, ID3D12CommandQueue *queue)
//	    on the render thread before each frame is presented; queue is the
//	    game's direct queue, or NULL until one is seen
//	void gm_resize(IDXGISwapChain *sc)
//	    before the swap chain's buffers are resized: release references to them
//	void gm_unload(void)
//	    before the plugin is unloaded; no game thread is inside it then
#ifndef GM_PLUGIN_H
#define GM_PLUGIN_H

enum {
	GM_HOOK_DETOUR = 1, // replace a function's first len bytes (no rip-relative operands)
	GM_HOOK_CALL = 2,   // redirect a 5-byte "call rel32"
};

// The hook site is where pattern ("e8 ?? ?? ?? ?? 48 8b", ?? = any byte)
// matches, which must be exactly once in the exe's code. For
// GM_HOOK_DETOUR its first len bytes must be fixed.
struct gm_hook {
	int kind;
	const char *pattern;
	int len; // bytes replaced at the site
	const char *name;
};

#endif
