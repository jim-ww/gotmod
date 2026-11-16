package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gotmod"
)

// First-person mod: settings in gotmod-fp.ini, F10 reloads.
// Keys: F6 toggle, PgUp/PgDn FOV, Insert/Delete near clip, F11 log angles.

const (
	vkF6     = 0x75
	vkPgUp   = 0x21
	vkPgDn   = 0x22
	vkInsert = 0x2d
	vkDelete = 0x2e
	vkF11    = 0x7a
)

var (
	cfgPath = filepath.Join(gotmod.GameDir(), "gotmod-fp.ini")
	cfg     = map[string]float64{}
	lines   []string // original file, to keep comments when saving
	on      bool
)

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
}

// logAngles dumps the camera driver's angle vectors (debug, F11).
func logAngles() {
	d := gotmod.FirstPersonDriver()
	if d == 0 {
		gotmod.Log("fp: no driver yet")
		return
	}
	cam, _ := gotmod.Eval("[exe+1edbe48]")
	gotmod.Log("fp: driver %x forward.z=%.3f +60: %.4f %.4f %.4f %.4f  +100: %.4f %.4f %.4f %.4f", d, gotmod.ReadF32(cam+0x108),
		gotmod.ReadF32(d+0x60), gotmod.ReadF32(d+0x64), gotmod.ReadF32(d+0x68), gotmod.ReadF32(d+0x6c),
		gotmod.ReadF32(d+0x100), gotmod.ReadF32(d+0x104), gotmod.ReadF32(d+0x108), gotmod.ReadF32(d+0x10c))
}

func setEnabled(want bool) {
	apply()
	if err := gotmod.FirstPerson(want); err != nil {
		gotmod.Log("fp: %v", err)
		return
	}
	if err := gotmod.FirstPersonBody(want, float32(cfg["body_idle_max"]), float32(cfg["body_move_max"]), float32(cfg["body_turn_speed"])); err != nil {
		gotmod.Log("fp: %v", err)
	}
	on = want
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
	gotmod.OnKey(vkF11, logAngles)
}
