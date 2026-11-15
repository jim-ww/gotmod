// Forwarding stubs for the 17 version.dll exports. Each export jumps
// through a pointer resolved from the system version.dll at load time.
#include <windows.h>

#define VERSION_EXPORTS(X)            \
	X(GetFileVersionInfoA)            \
	X(GetFileVersionInfoByHandle)     \
	X(GetFileVersionInfoExA)          \
	X(GetFileVersionInfoExW)          \
	X(GetFileVersionInfoSizeA)        \
	X(GetFileVersionInfoSizeExA)      \
	X(GetFileVersionInfoSizeExW)      \
	X(GetFileVersionInfoSizeW)        \
	X(GetFileVersionInfoW)            \
	X(VerFindFileA)                   \
	X(VerFindFileW)                   \
	X(VerInstallFileA)                \
	X(VerInstallFileW)                \
	X(VerLanguageNameA)               \
	X(VerLanguageNameW)               \
	X(VerQueryValueA)                 \
	X(VerQueryValueW)

#define DECLARE_PTR(name) void *p_##name;
VERSION_EXPORTS(DECLARE_PTR)

#define STUB(name)                                   \
	__asm__(".globl " #name "\n"                     \
		#name ":\n"                                  \
		"\tjmp *p_" #name "(%rip)\n"                 \
		".section .drectve\n"                        \
		".ascii \" -export:" #name "\"\n"            \
		".text\n");
VERSION_EXPORTS(STUB)

static HMODULE real;

__attribute__((constructor)) static void resolve(void) {
	char path[MAX_PATH];
	UINT n = GetSystemDirectoryA(path, MAX_PATH - 16);
	if (n == 0 || n >= MAX_PATH - 16)
		return;
	lstrcatA(path, "\\version.dll");
	real = LoadLibraryA(path);
	if (!real)
		return;
#define RESOLVE(name) p_##name = (void *)GetProcAddress(real, #name);
	VERSION_EXPORTS(RESOLVE)
}

int proxy_ok(void) { return real != NULL && p_GetFileVersionInfoSizeW != NULL; }
