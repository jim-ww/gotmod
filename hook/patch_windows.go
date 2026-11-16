package main

/*
int patch_code(unsigned long long addr, const unsigned char *bytes, int n);
*/
import "C"

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unsafe"
)

// originals holds the bytes replaced by each active patch. patchMu
// serialises patching: patch_code suspends every other thread, so two
// concurrent patchers would suspend each other.
var (
	patchMu   sync.Mutex
	originals = map[uint64][]byte{}
)

func writeCode(addr uint64, b []byte) error {
	patchMu.Lock()
	defer patchMu.Unlock()
	return writeCodeLocked(addr, b)
}

func writeCodeLocked(addr uint64, b []byte) error {
	for range 100 {
		switch C.patch_code(C.ulonglong(addr), (*C.uchar)(unsafe.Pointer(&b[0])), C.int(len(b))) {
		case 0:
			return nil
		case -2:
			time.Sleep(time.Millisecond)
		default:
			return fmt.Errorf("patch at %x failed", addr)
		}
	}
	return fmt.Errorf("patch at %x: a thread kept executing there", addr)
}

func parseHex(s string) ([]byte, error) { return hex.DecodeString(strings.ReplaceAll(s, ":", "")) }

// applyPatch replaces want with repl at addr, refusing if the current bytes
// differ (wrong game version or already patched).
func applyPatch(addr uint64, want, repl []byte) error {
	patchMu.Lock()
	defer patchMu.Unlock()
	if len(want) != len(repl) {
		return fmt.Errorf("expected and new bytes differ in length")
	}
	cur := make([]byte, len(want))
	if !readMem(uintptr(addr), cur) {
		return fmt.Errorf("cannot read %x", addr)
	}
	if bytes.Equal(cur, repl) {
		return nil
	}
	if !bytes.Equal(cur, want) {
		return fmt.Errorf("bytes at %x are % x, expected % x", addr, cur, want)
	}
	if err := writeCodeLocked(addr, repl); err != nil {
		return err
	}
	originals[addr] = cur
	return nil
}

func unpatchAll() error {
	addrs := make([]uint64, 0, len(originals))
	for a := range originals {
		addrs = append(addrs, a)
	}
	sort.Slice(addrs, func(i, j int) bool { return addrs[i] < addrs[j] })
	for _, a := range addrs {
		if err := writeCode(a, originals[a]); err != nil {
			return err
		}
		delete(originals, a)
	}
	return nil
}
