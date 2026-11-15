// Hardware data breakpoints on all game threads, with a vectored
// exception handler that counts which instructions trigger them.
#include <windows.h>
#include <tlhelp32.h>

#define SLOTS 1024

typedef struct {
	volatile LONG64 rip;
	volatile LONG hits;
	volatile LONG idx;
} hit;

static hit table[SLOTS];
static PVOID veh;
static volatile LONG armed;
static DWORD64 exec_addr[4]; // nonzero: slot is an execute breakpoint
static DWORD64 rcx_filter;   // exec hits only count when rcx matches (0 = any)

static void record(DWORD64 rip, int idx) {
	unsigned h = (unsigned)((rip >> 2) ^ (rip >> 13)) % SLOTS;
	for (int i = 0; i < SLOTS; i++) {
		hit *t = &table[(h + i) % SLOTS];
		if (t->rip == 0)
			InterlockedCompareExchange64(&t->rip, (LONG64)rip, 0);
		if (t->rip == (LONG64)rip) {
			t->idx = idx;
			InterlockedIncrement(&t->hits);
			return;
		}
	}
}

static LONG CALLBACK on_exception(PEXCEPTION_POINTERS e) {
	if (e->ExceptionRecord->ExceptionCode != EXCEPTION_SINGLE_STEP)
		return EXCEPTION_CONTINUE_SEARCH;
	CONTEXT *c = e->ContextRecord;
	for (int i = 0; i < 4; i++) {
		if (exec_addr[i] && c->Rip == exec_addr[i]) {
			// execute breakpoint: record the caller, resume past the trap
			if (!rcx_filter || c->Rcx == rcx_filter)
				record(*(DWORD64 *)c->Rsp, i);
			c->EFlags |= 0x10000; // RF
			c->Dr6 = 0;
			return EXCEPTION_CONTINUE_EXECUTION;
		}
	}
	DWORD64 dr6 = c->Dr6;
	int idx;
	if (dr6 & 0xf) {
		idx = (dr6 & 1) ? 0 : (dr6 & 2) ? 1 : (dr6 & 4) ? 2 : 3;
	} else if (armed && !(e->ContextRecord->EFlags & 0x100)) {
		// Wine may not fill Dr6; a single-step without the trap flag while
		// our breakpoints are armed is still ours.
		idx = -1;
	} else {
		return EXCEPTION_CONTINUE_SEARCH;
	}
	record(e->ContextRecord->Rip, idx);
	e->ContextRecord->Dr6 = 0;
	return EXCEPTION_CONTINUE_EXECUTION;
}

// hwbp_apply sets up to 4 write breakpoints (4 bytes each) on every thread
// except the caller; n == 0 clears them. Returns the number of threads set.
int hwbp_apply_kinds(const unsigned long long *addrs, const int *exec, int n, unsigned long long filter);

int hwbp_apply(const unsigned long long *addrs, int n) {
	int none[4] = {0, 0, 0, 0};
	return hwbp_apply_kinds(addrs, none, n, 0);
}

// hwbp_apply_kinds is hwbp_apply where exec[i] != 0 makes slot i an
// execute breakpoint that records return addresses of calls with rcx ==
// filter (or any rcx when filter is 0).
int hwbp_apply_kinds(const unsigned long long *addrs, const int *exec, int n, unsigned long long filter) {
	rcx_filter = filter;
	for (int i = 0; i < 4; i++)
		exec_addr[i] = (i < n && exec[i]) ? addrs[i] : 0;
	if (!veh)
		veh = AddVectoredExceptionHandler(1, on_exception);
	if (n > 0)
		armed = 1;
	DWORD self = GetCurrentThreadId(), pid = GetCurrentProcessId();
	HANDLE snap = CreateToolhelp32Snapshot(TH32CS_SNAPTHREAD, 0);
	if (snap == INVALID_HANDLE_VALUE)
		return -1;
	THREADENTRY32 te;
	te.dwSize = sizeof te;
	int count = 0;
	for (BOOL ok = Thread32First(snap, &te); ok; ok = Thread32Next(snap, &te)) {
		if (te.th32OwnerProcessID != pid || te.th32ThreadID == self)
			continue;
		HANDLE th = OpenThread(THREAD_GET_CONTEXT | THREAD_SET_CONTEXT | THREAD_SUSPEND_RESUME, FALSE, te.th32ThreadID);
		if (!th)
			continue;
		if (SuspendThread(th) != (DWORD)-1) {
			CONTEXT c;
			ZeroMemory(&c, sizeof c);
			c.ContextFlags = CONTEXT_DEBUG_REGISTERS;
			if (GetThreadContext(th, &c)) {
				DWORD64 dr7 = 0;
				c.Dr0 = c.Dr1 = c.Dr2 = c.Dr3 = 0;
				for (int i = 0; i < n && i < 4; i++) {
					(&c.Dr0)[i] = addrs[i];
					dr7 |= 1ull << (2 * i); // local enable
					if (!exec[i]) {
						dr7 |= 1ull << (16 + 4 * i); // break on write
						dr7 |= 3ull << (18 + 4 * i); // 4 bytes
					}
				}
				c.Dr7 = dr7;
				c.Dr6 = 0;
				if (SetThreadContext(th, &c))
					count++;
			}
			ResumeThread(th);
		}
		CloseHandle(th);
	}
	CloseHandle(snap);
	return count;
}

// hwbp_disarm stops claiming Dr6-less single-steps; call it a little after
// clearing so in-flight traps are still handled.
void hwbp_disarm(void) {
	armed = 0;
	for (int i = 0; i < 4; i++)
		exec_addr[i] = 0;
}

// hwbp_take copies and resets recorded hits; returns the number copied.
int hwbp_take(unsigned long long *rips, int *hits, int *idxs, int max) {
	int n = 0;
	for (int i = 0; i < SLOTS; i++) {
		if (table[i].rip == 0)
			continue;
		if (n < max) {
			rips[n] = (unsigned long long)table[i].rip;
			hits[n] = table[i].hits;
			idxs[n] = table[i].idx;
			n++;
		}
		table[i].rip = 0;
		table[i].hits = 0;
	}
	return n;
}
