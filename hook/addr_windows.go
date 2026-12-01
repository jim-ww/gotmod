package main

import (
	"encoding/binary"
	"fmt"
	"sync"

	"gotmod/sig"
)

// Game code is found by byte patterns (package sig) listed by the plugins,
// so mods are not tied to one game build.

var (
	addrMu sync.Mutex
	named  = map[string]uint64{}  // addresses plugins found, by entry name
	sigRVA = map[sig.Sig]uint64{} // resolved patterns
	code   sig.Code               // the exe's original .text, read once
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

func setAddr(name string, a uint64) {
	addrMu.Lock()
	named[name] = a
	addrMu.Unlock()
}

// addr returns the address a plugin found under name.
func addr(name string) (uint64, error) {
	addrMu.Lock()
	a, ok := named[name]
	addrMu.Unlock()
	if !ok {
		return 0, fmt.Errorf("no plugin found %s", name)
	}
	return a, nil
}

// scriptAddr is addr for scripts: 0 when not found.
func scriptAddr(name string) uint64 {
	a, _ := addr(name)
	return a
}

// resolveSig returns the RVA s points to in the running exe.
func resolveSig(s sig.Sig) (uint64, error) {
	key := s
	key.Name = ""
	addrMu.Lock()
	rva, ok := sigRVA[key]
	addrMu.Unlock()
	if ok {
		return rva, nil
	}
	if code.Data == nil {
		// .text only changes by our patches, which liveCode undoes in its
		// copy, so one copy serves every later search
		c, err := liveCode()
		if err != nil {
			return 0, err
		}
		code = c
	}
	rva, err := code.Resolve(s)
	if err != nil {
		return 0, err
	}
	addrMu.Lock()
	sigRVA[key] = rva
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
