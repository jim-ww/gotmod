// Hooks a plugin asks the host DLL to install (fp_sig_hooks). The host routes
// each to the plugin's fp_hook(index, rcx, rdx, r8, r9, original) while a
// plugin is loaded and to the original otherwise. Only the four register
// arguments are passed on, so hooked functions must take at most four
// integer or pointer arguments.
#ifndef FP_HOOK_H
#define FP_HOOK_H

enum {
	FP_HOOK_DETOUR = 1, // replace a function's first len bytes (no rip-relative operands)
	FP_HOOK_CALL = 2,   // redirect a 5-byte "call rel32"
};

// The hook site is where pattern ("e8 ?? ?? ?? ?? 48 8b", ?? = any byte)
// matches, which must be exactly once in the exe's code. For
// FP_HOOK_DETOUR its first len bytes must be fixed.
struct fp_hook {
	int kind;
	const char *pattern;
	int len; // bytes replaced at the site
	const char *name;
};

#endif
