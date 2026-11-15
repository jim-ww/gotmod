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
// watches the best candidates for writes.
func camFind() {
	var snap []rot
	prev := map[int]bool{}
	for {
		time.Sleep(50 * time.Millisecond)
		for _, k := range []int{vkF7, vkF8} {
			down := keyDown(k)
			pressed := down && !prev[k]
			prev[k] = down
			if !pressed {
				continue
			}
			switch k {
			case vkF7:
				logf("F7: snapshot")
				snap = scanRotations()
			case vkF8:
				if snap == nil {
					logf("F8: press F7 first")
					continue
				}
				analyze(snap)
				snap = nil
			}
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
