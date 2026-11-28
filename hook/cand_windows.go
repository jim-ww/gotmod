package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"time"
)

// A value scan limited to a pointer tree: start records every plausible
// number (a float or an int32 in 1..1e7), and each step keeps the ones that
// changed the way asked, e.g. dec after the player takes damage.

type cand struct {
	addr  uintptr
	path  string
	val   uint32
	isF32 bool // compared as float32, else as int32
}

var cands []cand

func plausible(v uint32) (asF32, asI32 bool) {
	f := math.Float32frombits(v)
	asF32 = f >= 1 && f <= 1e7
	asI32 = int32(v) >= 1 && int32(v) <= 1e7
	return
}

func candStart(root uint64, size, depth int) {
	snap := snapTree(root, size, depth, 20000)
	cands = cands[:0]
	for _, s := range snap {
		for off := 0; off+4 <= len(s.data); off += 4 {
			v := binary.LittleEndian.Uint32(s.data[off:])
			f, i := plausible(v)
			p := fmt.Sprintf("%s+%x", s.path, off)
			if f {
				cands = append(cands, cand{s.addr + uintptr(off), p, v, true})
			}
			if i {
				cands = append(cands, cand{s.addr + uintptr(off), p, v, false})
			}
		}
	}
	logf("  cand: %d blocks, %d candidates", len(snap), len(cands))
}

// cmp returns -1, 0 or 1 for new vs old.
func (c cand) cmp(v uint32) int {
	var a, b float64
	if c.isF32 {
		a, b = float64(math.Float32frombits(v)), float64(math.Float32frombits(c.val))
	} else {
		a, b = float64(int32(v)), float64(int32(c.val))
	}
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func candStep(op string) error {
	var keep func(int) bool
	switch op {
	case "dec":
		keep = func(c int) bool { return c < 0 }
	case "inc":
		keep = func(c int) bool { return c > 0 }
	case "same":
		keep = func(c int) bool { return c == 0 }
	case "changed":
		keep = func(c int) bool { return c != 0 }
	default:
		return fmt.Errorf("unknown cand step %q", op)
	}
	out := cands[:0]
	var b [4]byte
	for _, c := range cands {
		if !readMem(c.addr, b[:]) {
			continue
		}
		v := binary.LittleEndian.Uint32(b[:])
		f, i := plausible(v)
		if (c.isF32 && !f) || (!c.isF32 && !i) || !keep(c.cmp(v)) {
			continue
		}
		c.val = v
		out = append(out, c)
	}
	cands = out
	logf("  cand %s: %d left", op, len(cands))
	return nil
}

func (c cand) String() string {
	if c.isF32 {
		return fmt.Sprintf("%x %s f32 %g", c.addr, c.path, math.Float32frombits(c.val))
	}
	return fmt.Sprintf("%x %s i32 %d", c.addr, c.path, int32(c.val))
}

func candCmd(fs []string) error {
	if len(fs) == 0 {
		return fmt.Errorf("usage: cand start|dec|inc|same|changed|list|watch")
	}
	switch fs[0] {
	case "start":
		if len(fs) != 4 {
			return fmt.Errorf("usage: cand start <expr> <size> <depth>")
		}
		root, err := evalExpr(fs[1])
		if err != nil {
			return err
		}
		size, err1 := strconv.ParseUint(fs[2], 0, 32)
		depth, err2 := strconv.Atoi(fs[3])
		if err1 != nil || err2 != nil {
			return fmt.Errorf("bad size or depth")
		}
		candStart(root, int(size), depth)
	case "list":
		n := 50
		if len(fs) > 1 {
			if v, err := strconv.Atoi(fs[1]); err == nil {
				n = v
			}
		}
		logf("  cand: %d candidates", len(cands))
		for _, c := range cands[:min(n, len(cands))] {
			logf("    %v", c)
		}
	case "watch":
		ms := 1500
		if len(fs) > 1 {
			if v, err := strconv.Atoi(fs[1]); err == nil {
				ms = v
			}
		}
		var addrs []uint64
		for _, c := range cands {
			if len(addrs) == 4 {
				break
			}
			if len(addrs) == 0 || addrs[len(addrs)-1] != uint64(c.addr) {
				addrs = append(addrs, uint64(c.addr))
			}
		}
		if len(addrs) == 0 {
			return fmt.Errorf("no candidates")
		}
		watchAndLog(addrs, time.Duration(ms)*time.Millisecond)
	default:
		return candStep(fs[0])
	}
	return nil
}
