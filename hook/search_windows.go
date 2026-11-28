package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unsafe"
)

// parseVec reads "x,y,z" or an address expression holding 3 floats.
func parseVec(s string) ([3]float32, error) {
	var v [3]float32
	if parts := strings.Split(s, ","); len(parts) == 3 {
		for i, p := range parts {
			f, err := strconv.ParseFloat(p, 32)
			if err != nil {
				return v, err
			}
			v[i] = float32(f)
		}
		return v, nil
	}
	addr, err := evalExpr(s)
	if err != nil {
		return v, err
	}
	var b [12]byte
	if !readMem(uintptr(addr), b[:]) {
		return v, fmt.Errorf("cannot read vector at %x", addr)
	}
	for i := range 3 {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return v, nil
}

type nearHit struct {
	addr   uintptr
	layout string
	v      [3]float32
	d      float32
}

// findNear scans writable memory for 3-float vectors within r of p, both
// packed (x,y,z) and as the translation column of a row-major 3x4 matrix.
func findNear(p [3]float32, r float32) []nearHit {
	var out []nearHit
	const chunk = 16 << 20
	buf := make([]byte, chunk+64)
	r2 := r * r
	for _, reg := range writableRegions() {
		for off := uintptr(0); off < reg.size; off += chunk {
			n := min(uintptr(chunk+64), reg.size-off)
			b := buf[:n]
			if !readMem(reg.base+off, b) {
				continue
			}
			w := unsafe.Slice((*float32)(unsafe.Pointer(&b[0])), len(b)/4)
			limit := int(min(uintptr(chunk), n)) / 4
			for i := 0; i < limit; i++ {
				dx := w[i] - p[0]
				if dx*dx > r2 {
					continue
				}
				for _, l := range [2]struct {
					name string
					s    int
				}{{"vec", 1}, {"mat34", 4}} {
					if i+2*l.s >= len(w) {
						continue
					}
					dy, dz := w[i+l.s]-p[1], w[i+2*l.s]-p[2]
					if d := dx*dx + dy*dy + dz*dz; d <= r2 && len(out) < 5000 {
						out = append(out, nearHit{reg.base + off + uintptr(i*4), l.name, [3]float32{w[i], w[i+l.s], w[i+2*l.s]}, float32(math.Sqrt(float64(d)))})
					}
				}
			}
		}
	}
	return out
}

// snapshot of a pointer tree rooted at one block.
type snapBlock struct {
	addr uintptr
	path string
	data []byte
}

var lastSnap []snapBlock

func inRegions(regs []region, v uint64) bool {
	i := sort.Search(len(regs), func(i int) bool { return uint64(regs[i].base+regs[i].size) > v })
	return i < len(regs) && v >= uint64(regs[i].base)
}

// snapTree reads root and, breadth first, every block that 8-byte aligned
// heap pointers in it lead to, up to depth levels and maxBlocks blocks.
func snapTree(root uint64, size, depth, maxBlocks int) []snapBlock {
	regs := writableRegions()
	sort.Slice(regs, func(i, j int) bool { return regs[i].base < regs[j].base })
	seen := map[uint64]bool{root: true}
	type item struct {
		addr  uint64
		path  string
		level int
	}
	queue := []item{{root, "root", 0}}
	var out []snapBlock
	for len(queue) > 0 && len(out) < maxBlocks {
		it := queue[0]
		queue = queue[1:]
		b := make([]byte, size)
		if !readMem(uintptr(it.addr), b) {
			continue
		}
		out = append(out, snapBlock{uintptr(it.addr), it.path, b})
		if it.level >= depth {
			continue
		}
		for off := 0; off+8 <= size; off += 8 {
			v := binary.LittleEndian.Uint64(b[off:])
			if v&7 != 0 || seen[v] || !inRegions(regs, v) {
				continue
			}
			seen[v] = true
			queue = append(queue, item{v, fmt.Sprintf("%s>%x", it.path, off), it.level + 1})
		}
	}
	return out
}

type change struct {
	addr     uintptr
	path     string
	old, new float32
}

// diffSnap re-reads a snapshot and returns floats that changed between
// "visible" (~1) and "faded" (< 0.99) or that changed at all when all is set.
func diffSnap(snap []snapBlock, all bool) []change {
	var out []change
	for _, s := range snap {
		b := make([]byte, len(s.data))
		if !readMem(s.addr, b) {
			continue
		}
		for off := 0; off+4 <= len(b); off += 4 {
			o := math.Float32frombits(binary.LittleEndian.Uint32(s.data[off:]))
			n := math.Float32frombits(binary.LittleEndian.Uint32(b[off:]))
			if o == n || o != o || n != n {
				continue
			}
			fade := (o > 0.99 && o <= 1.0 && n >= 0 && n < 0.99) || (n > 0.99 && n <= 1.0 && o >= 0 && o < 0.99)
			if fade || all {
				out = append(out, change{s.addr + uintptr(off), fmt.Sprintf("%s+%x", s.path, off), o, n})
			}
		}
	}
	return out
}

type located struct {
	path string
	addr uintptr
	v    [3]float32
	d    float32
}

// locateIn searches snapshot blocks for 3-float vectors within r of p and
// reports each with its pointer path, so the path can be reused later.
func locateIn(snap []snapBlock, p [3]float32, r float32) []located {
	var out []located
	r2 := r * r
	for _, s := range snap {
		for off := 0; off+12 <= len(s.data); off += 4 {
			var v [3]float32
			for k := range 3 {
				v[k] = math.Float32frombits(binary.LittleEndian.Uint32(s.data[off+k*4:]))
			}
			dx, dy, dz := v[0]-p[0], v[1]-p[1], v[2]-p[2]
			if d := dx*dx + dy*dy + dz*dz; d <= r2 {
				out = append(out, located{fmt.Sprintf("%s+%x", s.path, off), s.addr + uintptr(off), v, float32(math.Sqrt(float64(d)))})
			}
		}
	}
	return out
}
