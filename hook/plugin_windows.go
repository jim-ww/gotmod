package main

/*
#include <wchar.h>
int plugin_unload(void);
const char *plugin_load(const wchar_t *path);
*/
import "C"

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"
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
}
