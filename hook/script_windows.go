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

// Scripts: F10 runs gotmod-probe.go (if present, else gotmod-probe.txt)
// with a yaegi interpreter, so new probe logic needs no game restart.
// Scripts import "gotmod" for the functions below.

func scriptPath() string {
	exe, _ := os.Executable()
	return filepath.Join(filepath.Dir(exe), "gotmod-probe.go")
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
	keyHandlers = map[int]func(){}
)

func onKey(vk int, fn func()) {
	keyMu.Lock()
	keyHandlers[vk] = fn
	keyMu.Unlock()
}

// pollScriptKeys calls handlers on key press, recovering script panics.
func pollScriptKeys() {
	prev := map[int]bool{}
	for {
		time.Sleep(30 * time.Millisecond)
		keyMu.Lock()
		hs := make(map[int]func(), len(keyHandlers))
		for k, f := range keyHandlers {
			hs[k] = f
		}
		keyMu.Unlock()
		for k, f := range hs {
			down := keyDown(k)
			if down && !prev[k] {
				func() {
					defer func() {
						if r := recover(); r != nil {
							logf("script key %#x: panic: %v", k, r)
						}
					}()
					f()
				}()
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
		"Sleep":   reflect.ValueOf(func(ms int) { time.Sleep(time.Duration(ms) * time.Millisecond) }),
		// FirstPerson(on) installs/removes the camera detour;
		// FirstPersonConfig(bonesOff, boneIdx, fwdCm, upCm) tunes it live.
		"FirstPerson":       reflect.ValueOf(firstPerson),
		"FirstPersonConfig": reflect.ValueOf(firstPersonConfig),
		// FirstPersonBody(on, idleMaxDeg, moveMaxDeg, turnDegPerSec): body yaw follows camera.
		"FirstPersonBody": reflect.ValueOf(firstPersonBody),
		// FirstPersonView(fovHorizontalDeg, nearClipCm), 0 = game value.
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
		// FirstPersonPoseStats() (calls, hits, model, attach) since the last call (debug).
		"FirstPersonPoseStats": reflect.ValueOf(firstPersonPoseStats),
		// OnKey(virtualKeyCode, fn) runs fn on key press until the next F10.
		"OnKey":   reflect.ValueOf(onKey),
		"GameDir": reflect.ValueOf(gameDir),
		// Generation() changes on every F10; loops should exit when it does.
		"Generation": reflect.ValueOf(scriptGen.Load),
	},
}

// runScript returns false if there is no script file.
func runScript() bool {
	path := scriptPath()
	if _, err := os.Stat(path); err != nil {
		return false
	}
	defer func() {
		if r := recover(); r != nil {
			logf("script: panic: %v", r)
		}
	}()
	keyMu.Lock()
	clear(keyHandlers)
	keyMu.Unlock()
	scriptGen.Add(1)
	i := interp.New(interp.Options{})
	if err := i.Use(stdlib.Symbols); err != nil {
		logf("script: %v", err)
		return true
	}
	if err := i.Use(scriptExports); err != nil {
		logf("script: %v", err)
		return true
	}
	start := time.Now()
	if _, err := i.EvalPath(path); err != nil {
		logf("script: %v", err)
	}
	logf("script: done in %v", time.Since(start).Round(time.Millisecond))
	return true
}
