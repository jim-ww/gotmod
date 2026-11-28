package main

/*
const char *present_install(void);
int game_window_shown(void);
*/
import "C"

import "time"

// installPresent hooks the swap chain for drawing plugins once the game
// window is up, so the game creates its own device first.
func installPresent() {
	for C.game_window_shown() == 0 {
		time.Sleep(500 * time.Millisecond)
	}
	time.Sleep(3 * time.Second)
	if e := C.present_install(); e != nil {
		logf("present: %s failed", C.GoString(e))
		return
	}
	logf("present: hooked")
}
