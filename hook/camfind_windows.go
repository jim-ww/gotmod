package main

import (
	"fmt"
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
	mv := compareRotations(snap, 30, 150)
	logf("F8: %d of %d rotations turned 30..150 degrees", len(mv), len(snap))
	// group by angle: the camera and its copies all turned by the same amount
	sort.Slice(mv, func(i, j int) bool { return mv[i].angle < mv[j].angle })
	for i, m := range mv[:min(len(mv), 200)] {
		logf("  #%d %x stride=%d angle=%.1f %s", i, m.addr, m.stride, m.angle, floats(m.now[:]))
	}
	base := uint64(exeBase())
	for round := 0; round*4 < min(len(mv), 32); round++ {
		var addrs []uint64
		for _, m := range mv[round*4 : min(len(mv), round*4+4)] {
			addrs = append(addrs, uint64(m.addr))
		}
		takeHits()
		n := watchWrites(addrs)
		time.Sleep(1500 * time.Millisecond)
		clearWatches()
		hits := takeHits()
		sort.Slice(hits, func(i, j int) bool { return hits[i].hits > hits[j].hits })
		logf("watch round %d on %d threads: %x", round, n, addrs)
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
