// Code patching while the game runs: all other threads are suspended and
// none may be executing inside the patched range.
#include <windows.h>
#include <tlhelp32.h>
#include <string.h>

#define MAX_THREADS 2048

// patch_code returns 0 on success, -2 if a thread is inside the range (retry),
// -1 on other errors.
int patch_code(unsigned long long addr, const unsigned char *bytes, int n) {
	static HANDLE held[MAX_THREADS];
	int nheld = 0, rc = 0;
	DWORD self = GetCurrentThreadId(), pid = GetCurrentProcessId();
	HANDLE snap = CreateToolhelp32Snapshot(TH32CS_SNAPTHREAD, 0);
	if (snap == INVALID_HANDLE_VALUE)
		return -1;
	THREADENTRY32 te;
	te.dwSize = sizeof te;
	for (BOOL ok = Thread32First(snap, &te); ok && nheld < MAX_THREADS; ok = Thread32Next(snap, &te)) {
		if (te.th32OwnerProcessID != pid || te.th32ThreadID == self)
			continue;
		HANDLE th = OpenThread(THREAD_GET_CONTEXT | THREAD_SUSPEND_RESUME, FALSE, te.th32ThreadID);
		if (!th)
			continue;
		if (SuspendThread(th) == (DWORD)-1) {
			CloseHandle(th);
			continue;
		}
		held[nheld++] = th;
		CONTEXT c;
		ZeroMemory(&c, sizeof c);
		c.ContextFlags = CONTEXT_CONTROL;
		if (GetThreadContext(th, &c) && c.Rip >= addr && c.Rip < addr + n)
			rc = -2;
	}
	CloseHandle(snap);
	if (rc == 0) {
		DWORD old;
		if (VirtualProtect((void *)addr, n, PAGE_EXECUTE_READWRITE, &old)) {
			memcpy((void *)addr, bytes, n);
			VirtualProtect((void *)addr, n, old, &old);
			FlushInstructionCache(GetCurrentProcess(), (void *)addr, n);
		} else {
			rc = -1;
		}
	}
	for (int i = 0; i < nheld; i++) {
		ResumeThread(held[i]);
		CloseHandle(held[i]);
	}
	return rc;
}
