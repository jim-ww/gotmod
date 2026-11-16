// Command recdiff lists fields of a gotmod-rec-<n>.bin recording that stay
// constant before the mark and change after it.
package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"math"
	"os"
)

const (
	hdr, drvSize, plySize = 24, 0x800, 0x1000
	after                 = 100
)

func main() {
	stable := flag.Int("stable", 40, "samples before the mark that must be constant")
	flag.Parse()
	for _, path := range flag.Args() {
		if err := diff(path, *stable); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}

func diff(path string, stable int) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	size := hdr + drvSize + plySize
	n := len(b) / size
	mark := n - after
	if mark < stable {
		return fmt.Errorf("%s: only %d samples before the mark", path, mark)
	}
	smp := func(i int) []byte { return b[i*size : (i+1)*size] }
	u32 := func(i, off int) uint32 { return binary.LittleEndian.Uint32(smp(i)[off:]) }
	fmt.Printf("%s: %d samples, mark at %d (t=%dms)\n", path, n, mark, binary.LittleEndian.Uint64(smp(mark)))
	for i := 1; i < n; i++ {
		for k, name := range []string{"driver", "player"} {
			if a, c := binary.LittleEndian.Uint64(smp(i - 1)[8+8*k:]), binary.LittleEndian.Uint64(smp(i)[8+8*k:]); a != c {
				fmt.Printf("  %s pointer %x -> %x at sample %d\n", name, a, c, i-mark)
			}
		}
	}
	for _, r := range []struct {
		name      string
		off, size int
	}{{"drv", hdr, drvSize}, {"ply", hdr + drvSize, plySize}} {
		for off := r.off; off < r.off+r.size; off += 4 {
			v0 := u32(mark-stable, off)
			constant := true
			for i := mark - stable; i < mark; i++ {
				if u32(i, off) != v0 {
					constant = false
					break
				}
			}
			if !constant {
				continue
			}
			first, last := -1, -1
			for i := mark; i < n; i++ {
				if u32(i, off) != v0 {
					if first < 0 {
						first = i
					}
					last = i
				}
			}
			if first < 0 {
				continue
			}
			fmt.Printf("  %s+%03x changed %+d..%+d:", r.name, off-r.off, first-mark, last-mark)
			for i := mark - 4; i < n; i += 4 {
				fmt.Printf(" %s", show(u32(i, off)))
			}
			fmt.Println()
		}
	}
	return nil
}

func show(v uint32) string {
	f := math.Float32frombits(v)
	if v != 0 && (f > 1e7 || f < -1e7 || (f < 1e-6 && f > -1e-6) || f != f) {
		return fmt.Sprintf("#%x", v)
	}
	return fmt.Sprintf("%.3g", f)
}
