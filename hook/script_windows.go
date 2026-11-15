package main

import (
	"os"
	"path/filepath"
	"reflect"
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
		// FirstPersonBody(on, idleMaxDeg, moveMaxDeg): body yaw follows camera.
		"FirstPersonBody": reflect.ValueOf(firstPersonBody),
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
