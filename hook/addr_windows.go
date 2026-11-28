package main

/*
#include <stdlib.h>
void host_set_addr(const char *name, unsigned long long v);
*/
import "C"

import (
	"encoding/binary"
	"fmt"
	"sync"
	"unsafe"

	"gotmod/sig"
)

// Game addresses are found by byte pattern (package sig) in the running
// exe, so the mod is not tied to one game build.

var (
	addrMu  sync.Mutex
	addrRVA = map[string]uint64{} // resolved sig.Game entries
	patRVA  = map[string]uint64{} // resolved plugin patterns
)

// liveCode copies the exe's .text from memory, with our own patches
// replaced by the original bytes.
func liveCode() (sig.Code, error) {
	base := exeBase()
	hdr := make([]byte, 0x1000)
	if !readMem(base, hdr) {
		return sig.Code{}, fmt.Errorf("cannot read the exe header")
	}
	pe := int(binary.LittleEndian.Uint32(hdr[0x3c:]))
	if pe+24 > len(hdr) || string(hdr[pe:pe+4]) != "PE\x00\x00" {
		return sig.Code{}, fmt.Errorf("bad PE header")
	}
	nsec := int(binary.LittleEndian.Uint16(hdr[pe+6:]))
	opt := int(binary.LittleEndian.Uint16(hdr[pe+20:]))
	for i := range nsec {
		s := pe + 24 + opt + 40*i
		if s+40 > len(hdr) {
			break
		}
		if string(hdr[s:s+6]) != ".text\x00" {
			continue
		}
		size := binary.LittleEndian.Uint32(hdr[s+8:])
		rva := binary.LittleEndian.Uint32(hdr[s+12:])
		d := make([]byte, size)
		if !readMem(base+uintptr(rva), d) {
			return sig.Code{}, fmt.Errorf("cannot read .text")
		}
		patchMu.Lock()
		for a, orig := range originals {
			if off := int64(a) - int64(base) - int64(rva); off >= 0 && off+int64(len(orig)) <= int64(len(d)) {
				copy(d[off:], orig)
			}
		}
		patchMu.Unlock()
		return sig.Code{Data: d, RVA: uint64(rva)}, nil
	}
	return sig.Code{}, fmt.Errorf("no .text section")
}

// resolveAddrs finds every sig.Game address; missing ones are logged and
// the features using them refuse to install.
func resolveAddrs() {
	code, err := liveCode()
	if err != nil {
		logf("addresses: %v", err)
		return
	}
	got, err := code.ResolveAll(sig.Game)
	addrMu.Lock()
	addrRVA = got
	addrMu.Unlock()
	for name, rva := range got {
		cs := C.CString(name)
		C.host_set_addr(cs, C.ulonglong(uint64(exeBase())+rva))
		C.free(unsafe.Pointer(cs))
	}
	if err != nil {
		logf("addresses: %v", err)
	}
	logf("addresses: found %d of %d", len(got), len(sig.Game))
}

// addr returns the absolute address of a sig.Game entry.
func addr(name string) (uint64, error) {
	addrMu.Lock()
	rva, ok := addrRVA[name]
	addrMu.Unlock()
	if !ok {
		return 0, fmt.Errorf("%s not found in this game build", name)
	}
	return uint64(exeBase()) + rva, nil
}

// scriptAddr is addr for scripts: 0 when not found.
func scriptAddr(name string) uint64 {
	a, _ := addr(name)
	return a
}

// findPattern returns the RVA of the unique match of pat.
func findPattern(pat string) (uint64, error) {
	addrMu.Lock()
	rva, ok := patRVA[pat]
	addrMu.Unlock()
	if ok {
		return rva, nil
	}
	code, err := liveCode()
	if err != nil {
		return 0, err
	}
	rva, err = code.Resolve(sig.Sig{Name: "pattern", Pat: pat})
	if err != nil {
		return 0, err
	}
	addrMu.Lock()
	patRVA[pat] = rva
	addrMu.Unlock()
	return rva, nil
}

// origBytes returns the n code bytes at a, as they were before our patches.
func origBytes(a uint64, n int) ([]byte, error) {
	patchMu.Lock()
	o, ok := originals[a]
	patchMu.Unlock()
	if ok && len(o) >= n {
		return append([]byte(nil), o[:n]...), nil
	}
	b := make([]byte, n)
	if !readMem(uintptr(a), b) {
		return nil, fmt.Errorf("cannot read %x", a)
	}
	return b, nil
}

// fixedPrefix reports whether the first n bytes of the named sig's pattern
// are all fixed, i.e. safe to copy into a trampoline as found.
func fixedPrefix(name string, n int) bool {
	s, ok := sig.Lookup(name)
	if !ok {
		return false
	}
	p, err := sig.Compile(s.Pat)
	if err != nil || s.Rel || s.Off != 0 || p.Len() < n {
		return false
	}
	return p.FixedPrefix(n)
}
