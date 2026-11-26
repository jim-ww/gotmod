package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gotmod"
)

// First-person mod: settings in gotmod-fp.ini, F10 reloads.
// Keys: F6 toggle, PgUp/PgDn FOV, Insert/Delete near clip, F11 mark a moment for the debug recorder,
// Home calibrate the eye point, End toggle body follow (debug).

const (
	vkF6     = 0x75
	vkPgUp   = 0x21
	vkPgDn   = 0x22
	vkInsert = 0x2d
	vkDelete = 0x2e
	vkF11    = 0x7a
	vkEnd    = 0x23
	vkHome   = 0x24
)

var (
	cfgPath = filepath.Join(gotmod.GameDir(), "gotmod-fp.ini")
	cfg     = map[string]float64{}
	lines   []string // original file, to keep comments when saving
	on      bool
	body    = true // End toggles body follow (debug)
	paused  bool   // body follow paused during stealth kills
)

// syncBody applies body follow. A pause only widens the limits to 180
// degrees (pass-through) instead of removing the detour, so no code is
// patched while the game runs.
func syncBody() {
	idle, move, turn := float32(cfg["body_idle_max"]), float32(cfg["body_move_max"]), float32(cfg["body_turn_speed"])
	if paused {
		idle, move, turn = 180, 180, 0
	}
	if err := gotmod.FirstPersonBody(on && body, idle, move, turn); err != nil {
		gotmod.Log("fp: %v", err)
	}
}

// player returns the character the camera follows.
func player() uint64 {
	cam := gotmod.ReadU64(gotmod.ExeBase() + 0x1edbe48)
	if cam == 0 {
		return 0
	}
	if p := gotmod.ReadU64(cam + 0x820); p != 0 {
		return p
	}
	return gotmod.ReadU64(cam + 0x808)
}

// Debug recorder: keeps the last 3 s of the camera driver and player
// entity, sampled every 50 ms. F11 marks a moment (press it as the kill
// starts); 5 s later the window is written to gotmod-rec-<n>.bin for
// offline diffing. Each sample: u64 ms, u64 driver, u64 player, then
// recDrv driver bytes and recPly player bytes.
const (
	recDrv, recPly = 0x800, 0x1000
	recBefore      = 60  // samples kept before the mark
	recAfter       = 100 // samples after it
)

var (
	gen     = gotmod.Generation() // loops stop when F10 loads a new script
	recMu   sync.Mutex
	recRing [][]byte
	recMark = -1 // samples still to take after a mark, -1 = none
	recN    int
)

func recorder() {
	start := time.Now()
	for gotmod.Generation() == gen {
		gotmod.Sleep(50)
		d, p := gotmod.FirstPersonDriver(), player()
		smp := make([]byte, 24, 24+recDrv+recPly)
		binary.LittleEndian.PutUint64(smp, uint64(time.Since(start).Milliseconds()))
		binary.LittleEndian.PutUint64(smp[8:], d)
		binary.LittleEndian.PutUint64(smp[16:], p)
		smp = append(smp, pad(gotmod.Read(d, recDrv), recDrv)...)
		smp = append(smp, pad(gotmod.Read(p, recPly), recPly)...)
		recMu.Lock()
		recRing = append(recRing, smp)
		if len(recRing) > recBefore+recAfter {
			recRing = recRing[1:]
		}
		if recMark > 0 {
			recMark--
		}
		if recMark == 0 {
			recMark = -1
			recN++
			name := filepath.Join(gotmod.GameDir(), fmt.Sprintf("gotmod-rec-%d.bin", recN))
			out := append([]byte(nil), bytesJoin(recRing)...)
			recMu.Unlock()
			if err := os.WriteFile(name, out, 0o644); err != nil {
				gotmod.Log("fp: %v", err)
			} else {
				gotmod.Log("fp: wrote %s", name)
			}
			continue
		}
		recMu.Unlock()
	}
}

// watchKill pauses body follow while the player's action state byte
// (kill_state_off, 0x14b) equals kill_state_val (4, a stealth kill), so the
// game keeps Jin aligned with the victim.
func watchKill() {
	for gotmod.Generation() == gen {
		gotmod.Sleep(15)
		p := player()
		want := false
		if p != 0 && cfg["kill_body_free"] != 0 {
			if b := gotmod.Read(p+uint64(cfg["kill_state_off"]), 1); b != nil {
				want = float64(b[0]) == cfg["kill_state_val"]
			}
		}
		if want != paused {
			paused = want
			gotmod.Log("fp: body follow paused=%v", paused)
			syncBody()
		}
	}
}

// calibrateEye stores the view-offset camera position (forward/up) in the
// head frame and fixes the camera there (Home). Stand still and look
// straight ahead.
func calibrateEye() {
	p := player()
	cam := gotmod.ReadU64(gotmod.ExeBase() + 0x1edbe48)
	if p == 0 || cam == 0 || !on {
		gotmod.Log("fp: calibrate: first person is off")
		return
	}
	bones := gotmod.ReadU64(p + 0x278)
	m := gotmod.Read(bones+uint64(cfg["head_bone"])*0x40, 0x40)
	c := gotmod.Read(cam+0x100, 12) // view forward
	if bones == 0 || m == nil || c == nil {
		gotmod.Log("fp: calibrate: no head bone")
		return
	}
	f := func(b []byte, i int) float64 {
		return float64(math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:])))
	}
	row := func(k int) [3]float64 { return [3]float64{f(m, 4*k), f(m, 4*k+1), f(m, 4*k+2)} }
	r0, r1, r2 := row(0), row(1), row(2)
	gotmod.Log("fp: head rows |r|=%.3f %.3f %.3f dots=%.3f %.3f %.3f", norm(r0), norm(r1), norm(r2), dot(r0, r1)/norm(r0)/norm(r1), dot(r0, r2)/norm(r0)/norm(r2), dot(r1, r2)/norm(r1)/norm(r2))
	// same frame as head_frame in fpcam_windows.c
	e0 := scale(r2, 1/norm(r2))
	u := sub(r1, scale(e0, dot(r1, e0)))
	e1 := scale(u, 1/norm(u))
	e2 := [3]float64{e0[1]*e1[2] - e0[2]*e1[1], e0[2]*e1[0] - e0[0]*e1[2], e0[0]*e1[1] - e0[1]*e1[0]}
	// the view-offset camera position (eye_blend 0), relative to the head
	fw, up := cfg["forward"], cfg["up"]
	d := [3]float64{f(c, 0) * fw, f(c, 1) * fw, f(c, 2)*fw + up}
	for k, e := range [][3]float64{e0, e1, e2} {
		cfg[[]string{"eye_x", "eye_y", "eye_z"}[k]] = math.Round(dot(d, e)*10) / 10
	}
	cfg["eye_blend"] = 1
	apply()
	save()
	gotmod.Log("fp: eye at %g %g %g in the head frame", cfg["eye_x"], cfg["eye_y"], cfg["eye_z"])
}

// logPoseStats logs pose hook counters for 10 s after load (debug).
func logPoseStats() {
	gotmod.FirstPersonPoseStats()
	for i := 0; i < 5 && gotmod.Generation() == gen; i++ {
		gotmod.Sleep(2000)
		calls, hits, model, attach := gotmod.FirstPersonPoseStats()
		gotmod.Log("fp: pose calls=%d head hits=%d with model pose=%d attached=%d in 2 s", calls, hits, model, attach)
	}
}

func dot(a, b [3]float64) float64 { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }
func norm(a [3]float64) float64   { return math.Sqrt(dot(a, a)) }
func scale(a [3]float64, k float64) [3]float64 {
	return [3]float64{a[0] * k, a[1] * k, a[2] * k}
}
func sub(a, b [3]float64) [3]float64 { return [3]float64{a[0] - b[0], a[1] - b[1], a[2] - b[2]} }

func pad(b []byte, n int) []byte {
	if len(b) == n {
		return b
	}
	return make([]byte, n)
}

func bytesJoin(bs [][]byte) []byte {
	var out []byte
	for _, b := range bs {
		out = append(out, b...)
	}
	return out
}

func mark() {
	recMu.Lock()
	defer recMu.Unlock()
	if recMark < 0 {
		recMark = recAfter
		gotmod.Log("fp: marked, recording 5 s")
	}
}

func load() {
	b, err := os.ReadFile(cfgPath)
	if err != nil {
		gotmod.Log("fp: %v", err)
		return
	}
	lines = strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	for _, l := range lines {
		kv, _, _ := strings.Cut(l, "#")
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			gotmod.Log("fp: bad value in %q", l)
			continue
		}
		cfg[strings.TrimSpace(k)] = f
	}
}

// save rewrites values in place, keeping comments; atomic via rename.
func save() {
	seen := map[string]bool{}
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		kv, comment, hasComment := strings.Cut(l, "#")
		k, _, ok := strings.Cut(kv, "=")
		k = strings.TrimSpace(k)
		if ok {
			if v, have := cfg[k]; have {
				l = fmt.Sprintf("%s = %g", k, v)
				if hasComment {
					l = fmt.Sprintf("%-18s # %s", l, strings.TrimSpace(comment))
				}
				seen[k] = true
			}
		}
		out = append(out, l)
	}
	keys := make([]string, 0)
	for k := range cfg {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, fmt.Sprintf("%s = %g", k, cfg[k]))
	}
	tmp := cfgPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(out, "\n")+"\n"), 0o644); err != nil {
		gotmod.Log("fp: save: %v", err)
		return
	}
	if err := os.Rename(tmp, cfgPath); err != nil {
		gotmod.Log("fp: save: %v", err)
	}
	lines = out
}

func apply() {
	gotmod.FirstPersonConfig(0x278, int(cfg["head_bone"]), float32(cfg["forward"]), float32(cfg["up"]))
	gotmod.FirstPersonView(float32(cfg["fov"]), float32(cfg["near"]))
	gotmod.FirstPersonPitch(float32(cfg["pitch_down"]), float32(cfg["pitch_up"]), int(cfg["pitch_angle_off"]), float32(cfg["pitch_angle_sign"]))
	gotmod.FirstPersonEye(float32(cfg["eye_x"]), float32(cfg["eye_y"]), float32(cfg["eye_z"]), float32(cfg["eye_blend"]))
	if cfg["hide_head"] != 0 {
		gotmod.FirstPersonHide(int(cfg["hide_first_bone"]), int(cfg["hide_last_bone"]))
	} else {
		gotmod.FirstPersonHide(-1, -1)
	}
	gotmod.FirstPersonChest(int(cfg["chest_bone"]), int(cfg["chest_axis"]), float32(cfg["pitch_down_side"]), float32(cfg["body_idle_max"]))
}

func setEnabled(want bool) {
	apply()
	if err := gotmod.FirstPerson(want); err != nil {
		gotmod.Log("fp: %v", err)
		return
	}
	on = want
	syncBody()
	gotmod.Log("fp: enabled=%v fov=%g near=%g", on, cfg["fov"], cfg["near"])
}

func adjust(key string, delta, lo, hi float64) func() {
	return func() {
		v := cfg[key] + delta
		if v < lo {
			v = lo
		}
		if v > hi {
			v = hi
		}
		cfg[key] = v
		apply()
		save()
		gotmod.Log("fp: %s=%g", key, v)
	}
}

func main() {
	load()
	defaults := map[string]float64{"kill_body_free": 1, "kill_state_off": 0x14b, "kill_state_val": 4, "eye_blend": 0, "hide_head": 1, "hide_first_bone": 18, "hide_last_bone": 499}
	for k, v := range defaults {
		if _, ok := cfg[k]; !ok {
			cfg[k] = v
			save()
		}
	}
	on = gotmod.ReadU64(gotmod.ExeBase()+0x7ec160)&0xffff == 0xb848
	setEnabled(cfg["enabled"] != 0)
	gotmod.OnKey(vkF6, func() {
		setEnabled(!on)
		if on {
			cfg["enabled"] = 1
		} else {
			cfg["enabled"] = 0
		}
		save()
	})
	gotmod.OnKey(vkPgUp, adjust("fov", 5, 0, 150))
	gotmod.OnKey(vkPgDn, adjust("fov", -5, 0, 150))
	gotmod.OnKey(vkInsert, adjust("near", 2, 0, 60))
	gotmod.OnKey(vkDelete, adjust("near", -2, 0, 60))
	go recorder()
	go watchKill()
	go logPoseStats()
	gotmod.OnKey(vkF11, mark)
	gotmod.OnKey(vkHome, calibrateEye)
	gotmod.OnKey(vkEnd, func() {
		body = !body
		syncBody()
		gotmod.Log("fp: body follow=%v", body)
	})
}
