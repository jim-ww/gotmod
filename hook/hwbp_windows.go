package main

/*
int hwbp_apply(const unsigned long long *addrs, int n);
int hwbp_take(unsigned long long *rips, int *hits, int *idxs, int max);
void hwbp_disarm(void);
int hwbp_apply_kinds(const unsigned long long *addrs, const int *exec, int n, unsigned long long filter);
*/
import "C"

import "unsafe"

type bpHit struct {
	rip  uint64
	hits int
	slot int
}

// watchWrites sets write breakpoints on up to 4 addresses and returns the
// number of threads armed.
func watchWrites(addrs []uint64) int {
	if len(addrs) == 0 {
		return int(C.hwbp_apply(nil, 0))
	}
	a := make([]C.ulonglong, len(addrs))
	for i, v := range addrs {
		a[i] = C.ulonglong(v)
	}
	return int(C.hwbp_apply((*C.ulonglong)(unsafe.Pointer(&a[0])), C.int(len(a))))
}

func clearWatches() { C.hwbp_apply(nil, 0) }

func disarm() { C.hwbp_disarm() }

func takeHits() []bpHit {
	const max = 1024
	rips := make([]C.ulonglong, max)
	hits := make([]C.int, max)
	idxs := make([]C.int, max)
	n := int(C.hwbp_take(&rips[0], &hits[0], &idxs[0], max))
	out := make([]bpHit, n)
	for i := range n {
		out[i] = bpHit{uint64(rips[i]), int(hits[i]), int(idxs[i])}
	}
	return out
}

// watchCalls sets an execute breakpoint on fn and records return
// addresses of calls whose rcx equals rcx (any when 0).
func watchCalls(fn, rcx uint64) int {
	a := []C.ulonglong{C.ulonglong(fn)}
	k := []C.int{1}
	return int(C.hwbp_apply_kinds(&a[0], &k[0], 1, C.ulonglong(rcx)))
}
