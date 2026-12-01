package main

/*
#include <wchar.h>
#include "native/plugin.h"
int plugin_open(const wchar_t *path);
int plugin_hooks(int c, struct gm_hook **out);
void plugin_init(int c, int ok);
int plugin_activate(int s, int c);
void *cell_alloc(unsigned long long site);
void cell_set(void *cell, void *target);
void *make_tramp(unsigned long long target, const unsigned char *prologue, int n);
*/
import "C"

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"gotmod/sig"
)

// Plugins are the gotmod-*.dll files next to the exe (native/plugin.h).
// Each is loaded from a copy, so the file in the game directory can be
// replaced while the game runs.
const (
	maxPlugins = 16 // NPLUG in plugin_windows.c
	hookDetour = 1  // GM_HOOK_DETOUR
	hookCall   = 2  // GM_HOOK_CALL
	hookAddr   = 3  // GM_ADDR
	gmRequired = 1  // GM_REQUIRED
)

type plugin struct {
	name  string
	stamp string // size and mtime of the loaded file
}

// site is a hooked place in the game's code.
type site struct {
	owner    string // plugin name
	kind     int
	addr     uint64
	orig     []byte         // the replaced bytes
	cell     unsafe.Pointer // the jump target cell
	original unsafe.Pointer // trampoline (detour) or call target
}

var (
	plugins [maxPlugins]*plugin // by slot
	pluginN int
	sites   = map[uint64]*site{}
)

// reloadPlugins loads new plugins, reloads changed ones and unloads those
// whose file is gone.
func reloadPlugins() {
	files, _ := filepath.Glob(filepath.Join(gameDir(), "gotmod-*.dll"))
	sort.Strings(files)
	want := map[string]bool{}
	for _, f := range files {
		want[strings.ToLower(filepath.Base(f))] = true
	}
	for s, p := range plugins {
		if p != nil && !want[p.name] {
			releaseSites(p.name, nil)
			C.plugin_activate(C.int(s), -1)
			plugins[s] = nil
			logf("plugin: unloaded %s", p.name)
		}
	}
	for _, f := range files {
		name := strings.ToLower(filepath.Base(f))
		s := slotOf(name)
		if s < 0 {
			logf("plugin: no free slot for %s", name)
			continue
		}
		loadPlugin(s, f)
	}
}

// slotOf returns the slot plugin name has or gets, -1 if none is free.
func slotOf(name string) int {
	free := -1
	for s, p := range plugins {
		if p != nil && p.name == name {
			return s
		}
		if p == nil && free < 0 {
			free = s
		}
	}
	return free
}

// loadPlugin loads src into slot s unless that file is already live.
func loadPlugin(s int, src string) {
	name := strings.ToLower(filepath.Base(src))
	fi, err := os.Stat(src)
	if err != nil {
		logf("plugin: %v", err)
		return
	}
	stamp := fmt.Sprintf("%d %d", fi.Size(), fi.ModTime().UnixNano())
	if p := plugins[s]; p != nil && p.stamp == stamp {
		return
	}
	b, err := os.ReadFile(src)
	if err != nil {
		logf("plugin: %v", err)
		return
	}
	pluginN++
	dst := filepath.Join(os.TempDir(), fmt.Sprintf("%s-%d-%d.dll", strings.TrimSuffix(name, ".dll"), os.Getpid(), pluginN))
	if err := os.WriteFile(dst, b, 0o644); err != nil {
		logf("plugin: %v", err)
		return
	}
	path, err := syscall.UTF16PtrFromString(dst)
	if err != nil {
		logf("plugin: %v", err)
		return
	}
	start := time.Now()
	c := C.plugin_open((*C.wchar_t)(unsafe.Pointer(path)))
	if c < 0 {
		if c == -1 {
			logf("plugin: load %s failed", name)
		} else {
			logf("plugin: %s needs gotmod API %d, this version.dll has %d: update the older of the two", name, -2-c, C.GM_API)
		}
		os.Remove(dst)
		return
	}
	var tab *C.struct_gm_hook
	n := int(C.plugin_hooks(c, &tab))
	var hooks []C.struct_gm_hook
	if n > 0 {
		hooks = unsafe.Slice(tab, n)
	}
	ok, live := prepareHooks(name, hooks)
	C.plugin_init(c, boolInt(ok))
	if !ok {
		live = nil
	}
	used := map[uint64]bool{}
	for _, l := range live {
		used[l.site.addr] = true
		if err := goLive(l.site, l.fn); err != nil {
			logf("plugin: %s %s: %v", name, l.name, err)
		}
	}
	releaseSites(name, used)
	if C.plugin_activate(C.int(s), c) != 0 {
		logf("plugin: a thread stayed in the old %s, it was not told to unload", name)
	}
	plugins[s] = &plugin{name: name, stamp: stamp}
	logf("plugin: loaded %s (%d bytes), %d hooks live, in %v", name, len(b), len(live), time.Since(start).Round(time.Millisecond))
}

func boolInt(b bool) C.int {
	if b {
		return 1
	}
	return 0
}

type liveHook struct {
	name string
	site *site
	fn   unsafe.Pointer
}

// prepareHooks finds every entry of a plugin's table and fills in its
// orig and addr fields. It returns whether all required entries were
// found, and the hooks to make live.
func prepareHooks(plugin string, hooks []C.struct_gm_hook) (bool, []liveHook) {
	ok := true
	var live []liveHook
	base := uint64(exeBase())
	for i := range hooks {
		h := &hooks[i]
		name := C.GoString(h.name)
		kind := int(h.kind)
		s := sig.Sig{Name: name, Pat: C.GoString(h.pattern), Off: int(h.off), Rel: h.rel_end > 0, End: int(h.rel_end)}
		rva, err := resolveSig(s)
		var st *site
		if err == nil && kind != hookAddr {
			st, err = prepareSite(plugin, kind, int(h.len), s, base+rva)
		}
		if err != nil {
			logf("plugin: %s %s: %v", plugin, name, err)
			if int(h.flags)&gmRequired != 0 {
				ok = false
			}
			continue
		}
		a := base + rva
		setAddr(name, a)
		if h.addr != nil {
			*h.addr = C.ulonglong(a)
		}
		if st == nil {
			continue
		}
		if h.orig != nil {
			*h.orig = st.original
		}
		if h.fn == nil {
			logf("plugin: %s %s: no function", plugin, name)
			continue
		}
		live = append(live, liveHook{name, st, h.fn})
	}
	return ok, live
}

// prepareSite returns the site at addr for plugin, reusing the one its
// previous copy hooked if it is the same kind of hook.
func prepareSite(plugin string, kind, n int, s sig.Sig, addr uint64) (*site, error) {
	switch kind {
	case hookDetour:
		p, err := sig.Compile(s.Pat)
		if err != nil {
			return nil, err
		}
		if n < 5 || n > 64 || s.Off != 0 || s.Rel || !p.FixedPrefix(n) {
			return nil, fmt.Errorf("the pattern must fix the %d detoured bytes (at least 5)", n)
		}
	case hookCall:
		n = 5
	default:
		return nil, fmt.Errorf("unknown kind %d", kind)
	}
	orig, err := origBytes(addr, n)
	if err != nil {
		return nil, err
	}
	if kind == hookCall && orig[0] != 0xe8 {
		return nil, fmt.Errorf("not a call rel32")
	}
	if st := sites[addr]; st != nil {
		if st.owner != plugin {
			return nil, fmt.Errorf("already hooked by %s", st.owner)
		}
		if st.kind == kind && string(st.orig) == string(orig) {
			return st, nil
		}
		return nil, fmt.Errorf("already hooked differently; restart the game")
	}
	st := &site{owner: plugin, kind: kind, addr: addr, orig: orig}
	if kind == hookDetour {
		st.original = C.make_tramp(C.ulonglong(addr), (*C.uchar)(unsafe.Pointer(&orig[0])), C.int(n))
	} else {
		st.original = unsafe.Pointer(uintptr(addr + 5 + uint64(int64(int32(binary.LittleEndian.Uint32(orig[1:]))))))
	}
	if st.original == nil {
		return nil, fmt.Errorf("cannot allocate a trampoline")
	}
	if st.cell = C.cell_alloc(C.ulonglong(addr)); st.cell == nil {
		return nil, fmt.Errorf("no memory near the site")
	}
	C.cell_set(st.cell, st.original)
	return st, nil
}

// goLive points the site's cell at fn, first writing the jump to the cell
// if the site is new.
func goLive(st *site, fn unsafe.Pointer) error {
	if sites[st.addr] == nil {
		rel := int64(uintptr(st.cell)) - int64(st.addr+5)
		if rel != int64(int32(rel)) {
			return fmt.Errorf("cell out of rel32 range")
		}
		repl := make([]byte, len(st.orig))
		repl[0] = 0xe9 // jmp rel32
		if st.kind == hookCall {
			repl[0] = 0xe8
		}
		binary.LittleEndian.PutUint32(repl[1:], uint32(int32(rel)))
		for i := 5; i < len(repl); i++ {
			repl[i] = 0x90
		}
		if err := applyPatch(st.addr, st.orig, repl); err != nil {
			return err
		}
		sites[st.addr] = st
	}
	C.cell_set(st.cell, fn)
	return nil
}

// releaseSites restores plugin's sites that are not in keep.
func releaseSites(plugin string, keep map[uint64]bool) {
	for a, st := range sites {
		if st.owner != plugin || keep[a] {
			continue
		}
		C.cell_set(st.cell, st.original)
		if err := writeCode(a, st.orig); err != nil {
			logf("plugin: restore exe+%x: %v", a-uint64(exeBase()), err)
			continue
		}
		patchMu.Lock()
		delete(originals, a)
		patchMu.Unlock()
		delete(sites, a)
	}
}
