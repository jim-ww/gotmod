package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"gotmod"
)

// First-person mod: settings in gotmod-fp.ini, F10 reloads.
// Keys: F6 toggle, PgUp/PgDn FOV, Insert/Delete near clip, F11 record camera driver (debug),
// End toggle body follow (debug).

const (
	vkF6     = 0x75
	vkPgUp   = 0x21
	vkPgDn   = 0x22
	vkInsert = 0x2d
	vkDelete = 0x2e
	vkF11    = 0x7a
	vkEnd    = 0x23
)

var (
	cfgPath = filepath.Join(gotmod.GameDir(), "gotmod-fp.ini")
	cfg     = map[string]float64{}
	lines   []string // original file, to keep comments when saving
	on      bool
	body    = true // End toggles body follow (debug)
	paused  bool   // body follow paused by the game (stealth kill)
	gen     = strconv.FormatInt(time.Now().UnixNano(), 10)
)

// syncBody installs body follow when wanted and not paused by the game.
func syncBody() {
	want := on && body && !paused
	if err := gotmod.FirstPersonBody(want, float32(cfg["body_idle_max"]), float32(cfg["body_move_max"]), float32(cfg["body_turn_speed"])); err != nil {
		gotmod.Log("fp: %v", err)
	}
}

// watch pauses body follow while the player is in a paired animation
// (stealth kill), so the game keeps Jin aligned with the victim. It logs
// transitions of candidate state fields. Stops when F10 loads a new script.
func watch() {
	os.Setenv("GOTMOD_FP_GEN", gen)
	var last [4]uint64
	for os.Getenv("GOTMOD_FP_GEN") == gen {
		gotmod.Sleep(15)
		cam := gotmod.ReadU64(gotmod.ExeBase() + 0x1edbe48)
		if cam == 0 {
			continue
		}
		p := gotmod.ReadU64(cam + 0x820)
		if p == 0 {
			p = gotmod.ReadU64(cam + 0x808)
		}
		if p == 0 {
			continue
		}
		cur := [4]uint64{
			gotmod.ReadU64(p+0x148) & 0xffffffff,
			gotmod.ReadU64(p+0x14c) & 0xffffffff,
			gotmod.ReadU64(p+0xf58) & 0xffffffff,
			gotmod.ReadU64(p+0xf94) & 0xffffffff,
		}
		if cur != last {
			gotmod.Log("fp: state 148=%08x 14c=%08x f58=%d f94=%d", cur[0], cur[1], cur[2], cur[3])
			last = cur
		}
		want := cfg["kill_body_free"] != 0 && cur[3] == 0
		if want != paused {
			paused = want
			gotmod.Log("fp: body follow paused=%v", paused)
			syncBody()
		}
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
	gotmod.FirstPersonChest(int(cfg["chest_bone"]), int(cfg["chest_axis"]), float32(cfg["pitch_down_side"]), float32(cfg["body_idle_max"]))
}

// record samples the camera driver and the player entity for 10 s and
// logs flag-like 4-byte fields (few distinct values) that changed, as a
// time series (debug, F11): press it, then do a stealth kill.
func record() {
	d := gotmod.FirstPersonDriver()
	cam := gotmod.ReadU64(gotmod.ExeBase() + 0x1edbe48)
	p := gotmod.ReadU64(cam + 0x820)
	if p == 0 {
		p = gotmod.ReadU64(cam + 0x808)
	}
	if d == 0 || p == 0 {
		gotmod.Log("fp: no driver/player yet")
		return
	}
	gotmod.Log("fp: recording driver %x player %x for 10 s", d, p)
	recordRegions(map[string][2]uint64{"drv": {d, 0x800}, "ply": {p, 0x1000}})
}

func recordRegions(regions map[string][2]uint64) {
	const n, every = 100, 100 // samples, ms
	samples := map[string][][]byte{}
	for i := 0; i < n; i++ {
		for name, r := range regions {
			if b := gotmod.Read(r[0], int(r[1])); b != nil {
				samples[name] = append(samples[name], b)
			}
		}
		gotmod.Sleep(every)
	}
	for name, ss := range samples {
		if len(ss) < 2 {
			continue
		}
		shown := 0
		for off := 0; off+4 <= len(ss[0]) && shown < 60; off += 4 {
			distinct := map[string]bool{}
			for _, smp := range ss {
				distinct[string(smp[off:off+4])] = true
			}
			if len(distinct) < 2 || len(distinct) > 6 {
				continue
			}
			shown++
			line := fmt.Sprintf("%s+%03x:", name, off)
			for i := 0; i < len(ss); i += 2 {
				v := uint32(ss[i][off]) | uint32(ss[i][off+1])<<8 | uint32(ss[i][off+2])<<16 | uint32(ss[i][off+3])<<24
				f := math.Float32frombits(v)
				if v != 0 && (f > 1e6 || f < -1e6 || (f < 1e-6 && f > -1e-6)) {
					line += fmt.Sprintf(" #%d", v)
				} else {
					line += fmt.Sprintf(" %.3g", f)
				}
			}
			gotmod.Log("fp: %s", line)
		}
	}
	gotmod.Log("fp: recording done")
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
	if _, ok := cfg["kill_body_free"]; !ok {
		cfg["kill_body_free"] = 1
		save()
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
	gotmod.OnKey(vkF11, func() { go record() })
	go watch()
	gotmod.OnKey(vkEnd, func() {
		body = !body
		syncBody()
		gotmod.Log("fp: body follow=%v", body)
	})
}
