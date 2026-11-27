package main

/*
#include <wchar.h>
int plugin_unload(void);
const char *plugin_load(const wchar_t *path);
int plugin_hook(int i, int *kind, const char **pattern, int *len, const char **name);
void *gen_entry(int k);
void gen_set(int k, void *orig, int index);
void *alloc_near(unsigned long long addr);
*/
import "C"

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"

	"gotmod/sig"
)

// The first-person plugin is loaded from a copy, so the original file in
// the game directory can be replaced while the game runs.
const pluginName = "gotmod-fp.dll"

var (
	pluginStamp string // size and mtime of the loaded plugin file
	pluginCopy  string
	pluginN     int
)

// reloadPlugin loads the plugin, or reloads it when its file changed.
func reloadPlugin() {
	src := filepath.Join(gameDir(), pluginName)
	fi, err := os.Stat(src)
	if err != nil {
		logf("plugin: %v", err)
		return
	}
	stamp := fmt.Sprintf("%d %d", fi.Size(), fi.ModTime().UnixNano())
	if stamp == pluginStamp {
		return
	}
	if C.plugin_unload() != 0 {
		logf("plugin: game threads stayed inside, keeping the old one")
		return
	}
	if pluginCopy != "" {
		os.Remove(pluginCopy)
	}
	b, err := os.ReadFile(src)
	if err != nil {
		logf("plugin: %v", err)
		return
	}
	pluginN++
	dst := filepath.Join(os.TempDir(), fmt.Sprintf("gotmod-fp-%d-%d.dll", os.Getpid(), pluginN))
	if err := os.WriteFile(dst, b, 0o644); err != nil {
		logf("plugin: %v", err)
		return
	}
	p, err := syscall.UTF16PtrFromString(dst)
	if err != nil {
		logf("plugin: %v", err)
		return
	}
	start := time.Now()
	if e := C.plugin_load((*C.wchar_t)(unsafe.Pointer(p))); e != nil {
		logf("plugin: load %s: %s failed", dst, C.GoString(e))
		os.Remove(dst)
		return
	}
	pluginStamp, pluginCopy = stamp, dst
	logf("plugin: loaded %s (%d bytes) in %v", pluginName, len(b), time.Since(start))
	syncPluginHooks()
}

const (
	hookDetour = 1 // FP_HOOK_DETOUR in native/fp_hook.h
	hookCall   = 2 // FP_HOOK_CALL
	genSlots   = 8 // NGEN in plugin_windows.c
)

// genHook is a plugin hook installed in a generic slot.
type genHook struct {
	kind int
	rva  uint64
	orig []byte
	d    *detour // hookDetour only
}

var genInstalled [genSlots]*genHook

// syncPluginHooks installs the hooks the loaded plugin lists and removes
// those it no longer lists.
func syncPluginHooks() {
	var want []genHook
	names := map[uint64]string{}
	base := uint64(exeBase())
	for i := 0; ; i++ {
		var kind, n C.int
		var pat, name *C.char
		if C.plugin_hook(C.int(i), &kind, &pat, &n, &name) == 0 {
			break
		}
		h, err := pluginHookSite(int(kind), C.GoString(pat), int(n))
		if err != nil {
			logf("plugin: hook %s: %v", C.GoString(name), err)
			h = genHook{kind: -1} // keeps the plugin's indexes
		}
		want = append(want, h)
		names[h.rva] = C.GoString(name)
	}
	// remove hooks the plugin dropped or changed
	for k, h := range genInstalled {
		if h == nil {
			continue
		}
		keep := false
		for _, w := range want {
			keep = keep || (w.kind == h.kind && w.rva == h.rva && bytes.Equal(w.orig, h.orig))
		}
		if keep {
			continue
		}
		if err := writeCode(base+h.rva, h.orig); err != nil {
			logf("plugin: remove hook %x: %v", h.rva, err)
			continue
		}
		patchMu.Lock()
		delete(originals, base+h.rva)
		patchMu.Unlock()
		genInstalled[k] = nil
		logf("plugin: removed hook exe+%x", h.rva)
	}
	for i, w := range want {
		if w.kind < 0 {
			continue
		}
		k := -1
		for j, h := range genInstalled {
			if h != nil && h.kind == w.kind && h.rva == w.rva {
				k = j
			}
		}
		if k >= 0 { // already installed: the plugin's index may have moved
			var orig unsafe.Pointer
			if h := genInstalled[k]; h.kind == hookDetour {
				orig = h.d.tramp
			} else {
				orig = unsafe.Pointer(uintptr(callTarget(base+w.rva, w.orig)))
			}
			C.gen_set(C.int(k), orig, C.int(i))
			continue
		}
		for j, h := range genInstalled {
			if h == nil {
				k = j
				break
			}
		}
		if k < 0 {
			logf("plugin: no free hook slot for exe+%x", w.rva)
			continue
		}
		h := w
		if err := installGenHook(k, i, &h); err != nil {
			logf("plugin: hook %s at exe+%x: %v", names[w.rva], w.rva, err)
			continue
		}
		genInstalled[k] = &h
		logf("plugin: hooked %s at exe+%x", names[w.rva], w.rva)
	}
}

// pluginHookSite finds a plugin hook's site and its original bytes.
func pluginHookSite(kind int, pat string, n int) (genHook, error) {
	if n <= 0 || n > 64 {
		return genHook{}, fmt.Errorf("bad length %d", n)
	}
	p, err := sig.Compile(pat)
	if err != nil {
		return genHook{}, err
	}
	if p.Len() < n || (kind == hookDetour && !p.FixedPrefix(n)) {
		return genHook{}, fmt.Errorf("pattern does not cover the %d hooked bytes", n)
	}
	rva, err := findPattern(pat)
	if err != nil {
		return genHook{}, err
	}
	orig, err := origBytes(uint64(exeBase())+rva, n)
	if err != nil {
		return genHook{}, err
	}
	return genHook{kind: kind, rva: rva, orig: orig}, nil
}

// callTarget decodes the target of the "call rel32" bytes b at addr.
func callTarget(addr uint64, b []byte) uint64 {
	return addr + 5 + uint64(int64(int32(binary.LittleEndian.Uint32(b[1:5]))))
}

func installGenHook(k, index int, h *genHook) error {
	addr := uint64(exeBase()) + h.rva
	entry := C.gen_entry(C.int(k))
	switch h.kind {
	case hookCall:
		if len(h.orig) != 5 || h.orig[0] != 0xe8 {
			return fmt.Errorf("not a call rel32")
		}
		thunk := C.alloc_near(C.ulonglong(addr))
		if thunk == nil {
			return fmt.Errorf("no memory near the call")
		}
		// jmp [rip+0]; dq entry
		t := unsafe.Slice((*byte)(thunk), 14)
		copy(t, []byte{0xff, 0x25, 0, 0, 0, 0})
		binary.LittleEndian.PutUint64(t[6:], uint64(uintptr(entry)))
		rel := int64(uintptr(thunk)) - int64(addr+5)
		if rel != int64(int32(rel)) {
			return fmt.Errorf("thunk out of rel32 range")
		}
		repl := []byte{0xe8, 0, 0, 0, 0}
		binary.LittleEndian.PutUint32(repl[1:], uint32(int32(rel)))
		C.gen_set(C.int(k), unsafe.Pointer(uintptr(callTarget(addr, h.orig))), C.int(index))
		return applyPatch(addr, h.orig, repl)
	case hookDetour:
		h.d = &detour{name: fmt.Sprintf("exe+%x", h.rva), n: len(h.orig), addr: addr, orig: h.orig}
		if err := h.d.prepare(); err != nil {
			return err
		}
		C.gen_set(C.int(k), h.d.tramp, C.int(index))
		return h.d.install(entry)
	}
	return fmt.Errorf("unknown hook kind %d", h.kind)
}
