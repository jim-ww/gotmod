package main

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Probe scripts let us inspect a running game without rebuilding: with
// GOTMOD_DEV=1 and no gotmod-*.go scripts, F10 re-reads gotmod-probe.txt next
// to the exe and runs it line by line.
//
//	dump <expr> <len>          log hex and floats
//	watch <expr> [expr...]     log instructions writing these (max 4)
//	callers <fn> [rcx=<expr>]  log return addresses of calls to fn
//	patch <expr> <old hex> <new hex>  replace code bytes if they match old
//	unpatch                    restore all patched bytes
//	near <x,y,z|expr> <dz> <radius>   find float vectors near a point (+dz up)
//	snap <expr> <size> <depth> snapshot a pointer tree
//	diff [all]                 compare with the last snap (fade-like changes)
//	locate <x,y,z|expr> <dz> <radius>  find vectors near a point inside the last snap, with paths
//	cand start <expr> <size> <depth>  value scan: every number in a pointer tree
//	cand dec|inc|same|changed  keep candidates whose value did that since the last step
//	cand list [n]              log candidates
//	cand watch <ms>            log instructions writing the first 4 candidates
//	wait <ms>
//
// expr: exe+<hex rva> | @name (an address a plugin found) | <hex addr> | [expr] (read pointer) | expr+<hex> | expr-<hex>

const vkF10 = 0x79

func probePath() string {
	exe, _ := os.Executable()
	return filepath.Join(filepath.Dir(exe), "gotmod-probe.txt")
}

func runProbe() {
	f, err := os.Open(probePath())
	if err != nil {
		logf("probe: %v", err)
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		logf("probe> %s", line)
		if err := probeLine(line); err != nil {
			logf("probe: %v", err)
		}
	}
	logf("probe: done")
}

func probeLine(line string) error {
	fs := strings.Fields(line)
	switch fs[0] {
	case "dump":
		if len(fs) != 3 {
			return fmt.Errorf("usage: dump <expr> <len>")
		}
		addr, err := evalExpr(fs[1])
		if err != nil {
			return err
		}
		n, err := strconv.ParseUint(fs[2], 0, 32)
		if err != nil {
			return err
		}
		dump(addr, int(n))
	case "watch":
		var addrs []uint64
		for _, e := range fs[1:min(len(fs), 5)] {
			a, err := evalExpr(e)
			if err != nil {
				return err
			}
			addrs = append(addrs, a)
		}
		watchAndLog(addrs, 1500*time.Millisecond)
	case "callers":
		fn, err := evalExpr(fs[1])
		if err != nil {
			return err
		}
		var rcx uint64
		if len(fs) > 2 {
			if rcx, err = evalExpr(strings.TrimPrefix(fs[2], "rcx=")); err != nil {
				return err
			}
		}
		base := uint64(exeBase())
		takeHits()
		n := watchCalls(fn, rcx)
		time.Sleep(1500 * time.Millisecond)
		clearWatches()
		time.Sleep(100 * time.Millisecond)
		disarm()
		hits := takeHits()
		sort.Slice(hits, func(i, j int) bool { return hits[i].hits > hits[j].hits })
		logf("  calls to %s rcx=%x on %d threads: %d callers", exeRel(fn, base), rcx, n, len(hits))
		for _, h := range hits[:min(len(hits), 16)] {
			logf("    caller %s hits=%d", exeRel(h.rip, base), h.hits)
		}
	case "patch":
		if len(fs) != 4 {
			return fmt.Errorf("usage: patch <expr> <old hex> <new hex>")
		}
		addr, err := evalExpr(fs[1])
		if err != nil {
			return err
		}
		old, err := parseHex(fs[2])
		if err != nil {
			return err
		}
		repl, err := parseHex(fs[3])
		if err != nil {
			return err
		}
		if err := applyPatch(addr, old, repl); err != nil {
			return err
		}
		logf("  patched %d bytes at %s", len(repl), exeRel(addr, uint64(exeBase())))
	case "unpatch":
		if err := unpatchAll(); err != nil {
			return err
		}
		logf("  restored all patches")
	case "near":
		if len(fs) != 4 {
			return fmt.Errorf("usage: near <x,y,z|expr> <dz> <radius>")
		}
		p, err := parseVec(fs[1])
		if err != nil {
			return err
		}
		dz, err1 := strconv.ParseFloat(fs[2], 32)
		r, err2 := strconv.ParseFloat(fs[3], 32)
		if err1 != nil || err2 != nil {
			return fmt.Errorf("bad dz or radius")
		}
		p[2] += float32(dz)
		hits := findNear(p, float32(r))
		sort.Slice(hits, func(i, j int) bool { return hits[i].v[2] > hits[j].v[2] })
		logf("  %d vectors within %.0f of %.1f %.1f %.1f (highest first)", len(hits), r, p[0], p[1], p[2])
		for _, h := range hits[:min(len(hits), 300)] {
			logf("    %x %s %.2f %.2f %.2f d=%.1f", h.addr, h.layout, h.v[0], h.v[1], h.v[2], h.d)
		}
	case "snap":
		if len(fs) != 4 {
			return fmt.Errorf("usage: snap <expr> <size> <depth>")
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
		lastSnap = snapTree(root, int(size), depth, 4000)
		logf("  snapshot of %d blocks", len(lastSnap))
	case "locate":
		if len(fs) != 4 {
			return fmt.Errorf("usage: locate <x,y,z|expr> <dz> <radius>")
		}
		p, err := parseVec(fs[1])
		if err != nil {
			return err
		}
		dz, err1 := strconv.ParseFloat(fs[2], 32)
		r, err2 := strconv.ParseFloat(fs[3], 32)
		if err1 != nil || err2 != nil {
			return fmt.Errorf("bad dz or radius")
		}
		p[2] += float32(dz)
		hits := locateIn(lastSnap, p, float32(r))
		sort.Slice(hits, func(i, j int) bool { return len(hits[i].path) < len(hits[j].path) })
		logf("  %d hits within %.0f of %.1f %.1f %.1f", len(hits), r, p[0], p[1], p[2])
		for _, h := range hits[:min(len(hits), 400)] {
			logf("    %s (%x) %.2f %.2f %.2f d=%.1f", h.path, h.addr, h.v[0], h.v[1], h.v[2], h.d)
		}
	case "diff":
		cs := diffSnap(lastSnap, len(fs) > 1 && fs[1] == "all")
		logf("  %d changes", len(cs))
		for _, c := range cs[:min(len(cs), 300)] {
			logf("    %x %s %.4f -> %.4f", c.addr, c.path, c.old, c.new)
		}
	case "cand":
		return candCmd(fs[1:])
	case "wait":
		ms, err := strconv.Atoi(fs[1])
		if err != nil {
			return err
		}
		time.Sleep(time.Duration(ms) * time.Millisecond)
	default:
		return fmt.Errorf("unknown command %q", fs[0])
	}
	return nil
}

func readU64(addr uint64) (uint64, bool) {
	var b [8]byte
	if !readMem(uintptr(addr), b[:]) {
		return 0, false
	}
	return binary.LittleEndian.Uint64(b[:]), true
}

// evalExpr evaluates the small address language described above.
func evalExpr(s string) (uint64, error) {
	p := &exprParser{s: s}
	v, err := p.sum()
	if err != nil {
		return 0, err
	}
	if p.i != len(s) {
		return 0, fmt.Errorf("trailing %q in %q", s[p.i:], s)
	}
	return v, nil
}

type exprParser struct {
	s string
	i int
}

func (p *exprParser) sum() (uint64, error) {
	v, err := p.term()
	if err != nil {
		return 0, err
	}
	for p.i < len(p.s) && (p.s[p.i] == '+' || p.s[p.i] == '-') {
		op := p.s[p.i]
		p.i++
		w, err := p.term()
		if err != nil {
			return 0, err
		}
		if op == '+' {
			v += w
		} else {
			v -= w
		}
	}
	return v, nil
}

func (p *exprParser) term() (uint64, error) {
	if p.i >= len(p.s) {
		return 0, fmt.Errorf("unexpected end of %q", p.s)
	}
	if p.s[p.i] == '[' {
		p.i++
		v, err := p.sum()
		if err != nil {
			return 0, err
		}
		if p.i >= len(p.s) || p.s[p.i] != ']' {
			return 0, fmt.Errorf("missing ] in %q", p.s)
		}
		p.i++
		ptr, ok := readU64(v)
		if !ok {
			return 0, fmt.Errorf("cannot read pointer at %x", v)
		}
		return ptr, nil
	}
	if p.s[p.i] == '@' {
		j := p.i + 1
		for j < len(p.s) && (unicode.IsLetter(rune(p.s[j])) || unicode.IsDigit(rune(p.s[j]))) {
			j++
		}
		a, err := addr(p.s[p.i+1 : j])
		if err != nil {
			return 0, err
		}
		p.i = j
		return a, nil
	}
	if strings.HasPrefix(p.s[p.i:], "exe") {
		p.i += 3
		return uint64(exeBase()), nil
	}
	j := p.i
	for j < len(p.s) && strings.IndexByte("0123456789abcdefABCDEFx", p.s[j]) >= 0 {
		j++
	}
	v, err := strconv.ParseUint(strings.TrimPrefix(p.s[p.i:j], "0x"), 16, 64)
	if err != nil {
		return 0, fmt.Errorf("bad number in %q", p.s)
	}
	p.i = j
	return v, nil
}

func dump(addr uint64, n int) {
	buf := make([]byte, n)
	if !readMem(uintptr(addr), buf) {
		logf("  cannot read %d bytes at %x", n, addr)
		return
	}
	for off := 0; off < n; off += 16 {
		row := buf[off:min(n, off+16)]
		var fl strings.Builder
		for k := 0; k+4 <= len(row); k += 4 {
			fmt.Fprintf(&fl, "%12.4f", math.Float32frombits(binary.LittleEndian.Uint32(row[k:])))
		}
		logf("  %x +%03x: % x |%s", addr+uint64(off), off, row, fl.String())
	}
}

func watchAndLog(addrs []uint64, d time.Duration) {
	base := uint64(exeBase())
	takeHits()
	n := watchWrites(addrs)
	time.Sleep(d)
	clearWatches()
	time.Sleep(100 * time.Millisecond)
	disarm()
	hits := takeHits()
	sort.Slice(hits, func(i, j int) bool { return hits[i].hits > hits[j].hits })
	logf("  watched %x on %d threads: %d writers", addrs, n, len(hits))
	for _, h := range hits[:min(len(hits), 16)] {
		logf("    writer %s hits=%d slot=%d", exeRel(h.rip, base), h.hits, h.slot)
	}
}
