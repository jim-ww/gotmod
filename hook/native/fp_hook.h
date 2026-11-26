// Hooks a plugin asks the host DLL to install (fp_hooks). The host routes
// each to the plugin's fp_hook(index, rcx, rdx, r8, r9, original) while a
// plugin is loaded and to the original otherwise. Only the four register
// arguments are passed on, so hooked functions must take at most four
// integer or pointer arguments.
#ifndef FP_HOOK_H
#define FP_HOOK_H

enum {
	FP_HOOK_DETOUR = 1, // replace a function's first len bytes (no rip-relative operands)
	FP_HOOK_CALL = 2,   // redirect a 5-byte "call rel32" at rva
};

struct fp_hook {
	int kind;
	unsigned int rva;           // relative to the exe base
	int len;                    // bytes of orig
	unsigned char orig[32];     // expected bytes at rva
	const char *name;
};

#endif
