package main

/*
int proxy_ok(void);
*/
import "C"

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// logPath is next to the game exe.
func logPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "gotmod-hook.log"
	}
	return filepath.Join(filepath.Dir(exe), "gotmod-hook.log")
}

func logf(format string, args ...any) {
	f, err := os.OpenFile(logPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s "+format+"\n", append([]any{time.Now().Format("15:04:05.000")}, args...)...)
}

// gameExe is the only process mod code runs in; other processes that
// import version.dll (e.g. crs-handler.exe) get the plain proxy.
const gameExe = "ghostoftsushima.exe"

func init() {
	exe, err := os.Executable()
	if err != nil || !strings.EqualFold(filepath.Base(exe), gameExe) {
		return
	}
	go func() {
		logf("loaded into %s, proxy_ok=%v, base=%x", exe, C.proxy_ok() != 0, exeBase())
		resolveAddrs()
		reloadPlugins()
		go installPresent()
		go pollScriptKeys()
		runScripts()
		if devMode() {
			go camFind()
		}
		reloadKeys()
	}()
}

// devMode enables the developer tools (F7-F9 camera finder,
// gotmod-probe.txt) when the game runs with GOTMOD_DEV=1.
func devMode() bool { return os.Getenv("GOTMOD_DEV") == "1" }

// reloadKeys reloads the plugins and the scripts on F10.
func reloadKeys() {
	keys := make(chan int, 4)
	go pollKeys(keys, vkF10)
	for range keys {
		reloadPlugins()
		if !runScripts() && devMode() {
			runProbe()
		}
	}
}
