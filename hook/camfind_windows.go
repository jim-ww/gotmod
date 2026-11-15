package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

const (
	vkF7 = 0x76
	vkF8 = 0x77
)

// camFind runs the camera finder: F7 snapshots rotations, F8 compares and
// watches the best candidates for writes. Keys are polled on their own
// goroutine so presses during a long scan are queued, not lost.
func camFind() {
	keys := make(chan int, 8)
	go pollKeys(keys, vkF7, vkF8)
	var snap []rot
	for k := range keys {
		switch k {
		case vkF7:
			logf("F7: snapshot")
			snap = scanRotations()
			beep()
		case vkF8:
			if snap == nil {
				logf("F8: press F7 first")
				continue
			}
			analyze(snap)
			snap = nil
			beep()
		}
	}
}

func pollKeys(out chan<- int, vks ...int) {
	prev := map[int]bool{}
	for {
		time.Sleep(30 * time.Millisecond)
		for _, k := range vks {
			down := keyDown(k)
			if down && !prev[k] {
				select {
				case out <- k:
				default:
				}
			}
			prev[k] = down
		}
	}
}

func analyze(snap []rot) {
	mv := compareRotations(snap, 20, 160)
	logf("F8: %d of %d rotations turned 20..160 degrees", len(mv), len(snap))
	// The camera and its copies turned by exactly the same angle; group by
	// angle rounded to 0.05 degrees and report the biggest groups.
	groups := map[int][]moved{}
	for _, m := range mv {
		k := int(math.Round(m.angle * 20))
		groups[k] = append(groups[k], m)
	}
	keys := make([]int, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return len(groups[keys[i]]) > len(groups[keys[j]]) })
	var watch []uint64
	for gi, k := range keys[:min(len(keys), 15)] {
		g := groups[k]
		logf("group %d: angle=%.2f count=%d", gi, float64(k)/20, len(g))
		for _, m := range g[:min(len(g), 6)] {
			logf("    %x stride=%d %s", m.addr, m.stride, floats(m.now[:]))
		}
		if gi < 4 {
			for _, m := range g[:min(len(g), 2)] {
				watch = append(watch, uint64(m.addr))
			}
		}
	}
	base := uint64(exeBase())
	for round := 0; round*4 < len(watch); round++ {
		addrs := watch[round*4 : min(len(watch), round*4+4)]
		logf("watch round %d: arming %x", round, addrs)
		takeHits()
		n := watchWrites(addrs)
		time.Sleep(1500 * time.Millisecond)
		clearWatches()
		time.Sleep(100 * time.Millisecond)
		disarm()
		hits := takeHits()
		sort.Slice(hits, func(i, j int) bool { return hits[i].hits > hits[j].hits })
		logf("watch round %d: %d threads armed, %d writers", round, n, len(hits))
		for _, h := range hits[:min(len(hits), 12)] {
			logf("    writer %s hits=%d slot=%d", exeRel(h.rip, base), h.hits, h.slot)
		}
	}
	logf("F8: done")
}

func exeRel(rip, base uint64) string {
	if rip >= base && rip < base+0x4000000 {
		return fmt.Sprintf("exe+%x", rip-base)
	}
	return fmt.Sprintf("%x", rip)
}

func floats(v []float32) string {
	var b strings.Builder
	for _, f := range v {
		fmt.Fprintf(&b, "%.3f ", f)
	}
	return b.String()
}
