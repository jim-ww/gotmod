package main

import (
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"github.com/traefik/yaegi/interp"
	"github.com/traefik/yaegi/stdlib"
)

// Scripts: every gotmod-*.go next to the exe runs in its own yaegi
// interpreter at game start and again on each F10, so script changes need
// no game restart. Scripts import "gotmod" for the functions below.

func scriptPaths() []string {
	exe, _ := os.Executable()
	m, _ := filepath.Glob(filepath.Join(filepath.Dir(exe), "gotmod-*.go"))
	return m
}

func scriptRead(addr uint64, n int) []byte {
	b := make([]byte, n)
	if !readMem(uintptr(addr), b) {
		return nil
	}
	return b
}

func scriptReadU64(addr uint64) uint64 {
	v, _ := readU64(addr)
	return v
}

func scriptReadF32(addr uint64) float32 {
	b := scriptRead(addr, 4)
	if b == nil {
		return 0
	}
	return f32(b, 0)
}

// scriptGen counts script runs; a script's goroutines compare it with the
// value they started with to stop after the next F10.
var scriptGen atomic.Int64

// Hotkeys registered by the current script; cleared before each F10 run.
var (
	keyMu       sync.Mutex
	keyHandlers = map[int][]func(){}
)

func onKey(vk int, fn func()) {
	keyMu.Lock()
	keyHandlers[vk] = append(keyHandlers[vk], fn)
	keyMu.Unlock()
}

// pollScriptKeys calls handlers on key press, recovering script panics.
func pollScriptKeys() {
	prev := map[int]bool{}
	for {
		time.Sleep(30 * time.Millisecond)
		keyMu.Lock()
		hs := make(map[int][]func(), len(keyHandlers))
		for k, fs := range keyHandlers {
			hs[k] = fs
		}
		keyMu.Unlock()
		for k, fs := range hs {
			down := keyDown(k)
			if down && !prev[k] {
				for _, f := range fs {
					func() {
						defer func() {
							if r := recover(); r != nil {
								logf("script key %#x: panic: %v", k, r)
							}
						}()
						f()
					}()
				}
			}
			prev[k] = down
		}
	}
}

func gameDir() string {
	exe, _ := os.Executable()
	return filepath.Dir(exe)
}

var scriptExports = interp.Exports{
	"gotmod/gotmod": {
		"Log":     reflect.ValueOf(func(format string, a ...any) { logf("  "+format, a...) }),
		"Probe":   reflect.ValueOf(probeLine),
		"Eval":    reflect.ValueOf(evalExpr),
		"Read":    reflect.ValueOf(scriptRead),
		"ReadU64": reflect.ValueOf(scriptReadU64),
		"ReadF32": reflect.ValueOf(scriptReadF32),
		"Write":   reflect.ValueOf(writeData),
		"ExeBase": reflect.ValueOf(func() uint64 { return uint64(exeBase()) }),
		// Addr(name) is the address of a sig.Game entry, 0 if not found.
		"Addr":  reflect.ValueOf(scriptAddr),
		"Sleep": reflect.ValueOf(func(ms int) { time.Sleep(time.Duration(ms) * time.Millisecond) }),
		// FirstPerson(on) installs/removes the camera detour;
		// FirstPersonConfig(bonesOff, boneIdx, fwdCm, upCm) tunes it live.
		"FirstPerson":       reflect.ValueOf(firstPerson),
		"FirstPersonConfig": reflect.ValueOf(firstPersonConfig),
		// FirstPersonBody(on, idleMaxDeg, moveMaxDeg, turnDegPerSec): body yaw follows camera.
		"FirstPersonBody": reflect.ValueOf(firstPersonBody),
		// FirstPersonView(fovHorizontalDeg, nearClipCm, aimFovDeg), 0 = game value.
		"FirstPersonView": reflect.ValueOf(firstPersonView),
		// FirstPersonPitch(downDeg, upDeg, driverAngleOff, sign); FirstPersonDriver() = camera driver.
		"FirstPersonPitch":  reflect.ValueOf(firstPersonPitch),
		"FirstPersonDriver": reflect.ValueOf(firstPersonDriver),
		// FirstPersonChest(boneIdx, axisRow, pitchDownSideDeg, sideRefDeg).
		"FirstPersonChest": reflect.ValueOf(firstPersonChest),
		// FirstPersonEye(x, y, z, blend): camera fixed in the head bone's frame.
		"FirstPersonEye": reflect.ValueOf(firstPersonEye),
		// FirstPersonHide(first, last): collapse bones first..last (the head), -1 = off.
		"FirstPersonHide": reflect.ValueOf(firstPersonHide),
		// OnKey(virtualKeyCode, fn) runs fn on key press until the next F10.
		"OnKey":   reflect.ValueOf(onKey),
		"GameDir": reflect.ValueOf(gameDir),
		// Generation() changes on every F10; loops should exit when it does.
		"Generation": reflect.ValueOf(scriptGen.Load),
	},
}

// runScripts returns false if there are no script files.
func runScripts() bool {
	paths := scriptPaths()
	if len(paths) == 0 {
		return false
	}
	keyMu.Lock()
	clear(keyHandlers)
	keyMu.Unlock()
	scriptGen.Add(1)
	for _, p := range paths {
		runScript(p)
	}
	return true
}

func runScript(path string) {
	name := filepath.Base(path)
	defer func() {
		if r := recover(); r != nil {
			logf("script %s: panic: %v", name, r)
		}
	}()
	i := interp.New(interp.Options{})
	if err := i.Use(stdlib.Symbols); err != nil {
		logf("script %s: %v", name, err)
		return
	}
	if err := i.Use(scriptExports); err != nil {
		logf("script %s: %v", name, err)
		return
	}
	start := time.Now()
	if _, err := i.EvalPath(path); err != nil {
		logf("script %s: %v", name, err)
	}
	logf("script %s: done in %v", name, time.Since(start).Round(time.Millisecond))
}
