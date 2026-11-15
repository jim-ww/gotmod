package main

/*
int proxy_ok(void);
*/
import "C"

import (
	"fmt"
	"os"
	"path/filepath"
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

func init() {
	go func() {
		exe, _ := os.Executable()
		logf("loaded into %s, proxy_ok=%v", exe, C.proxy_ok() != 0)
	}()
}
