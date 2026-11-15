package main

import (
	"encoding/binary"
	"math"
	"sort"
	"time"
	"unsafe"
)

// rot is a candidate 3x3 rotation found in game memory. Rows are 3 floats
// each, stride bytes apart. Values are stored as int16 so our own copy is
// never mistaken for a matrix by a later scan.
type rot struct {
	addr   uintptr
	stride uint8
	m      [9]int16
}

const maxCandidates = 4 << 20

func f32(b []byte, off int) float32 { return math.Float32frombits(binary.LittleEndian.Uint32(b[off:])) }

func near(v, want, eps float32) bool { return v > want-eps && v < want+eps }

// matrixAt reports whether b[off:] holds an orthonormal right-handed 3x3
// with the given row stride that is not axis-aligned.
func matrixAt(b []byte, off, stride int) ([9]float32, bool) {
	var m [9]float32
	if off+2*stride+12 > len(b) {
		return m, false
	}
	for r := range 3 {
		for c := range 3 {
			m[r*3+c] = f32(b, off+r*stride+c*4)
		}
	}
	for r := range 3 {
		x, y, z := m[r*3], m[r*3+1], m[r*3+2]
		if !near(x*x+y*y+z*z, 1, 2e-3) {
			return m, false
		}
	}
	dot := func(i, j int) float32 { return m[i*3]*m[j*3] + m[i*3+1]*m[j*3+1] + m[i*3+2]*m[j*3+2] }
	if !near(dot(0, 1), 0, 2e-3) || !near(dot(0, 2), 0, 2e-3) || !near(dot(1, 2), 0, 2e-3) {
		return m, false
	}
	det := m[0]*(m[4]*m[8]-m[5]*m[7]) - m[1]*(m[3]*m[8]-m[5]*m[6]) + m[2]*(m[3]*m[7]-m[4]*m[6])
	if !near(det, 1, 5e-3) {
		return m, false
	}
	axis := 0
	for _, v := range m {
		if a := float32(math.Abs(float64(v))); a < 1e-3 || a > 0.999 {
			axis++
		}
	}
	return m, axis < 9
}

func pack(m [9]float32) (p [9]int16) {
	for i, v := range m {
		p[i] = int16(v * 32767)
	}
	return p
}

// angleBetween returns the rotation angle in degrees between a and b.
func angleBetween(a [9]int16, b [9]float32) float64 {
	var t float64
	for i := range 9 {
		t += float64(a[i]) / 32767 * float64(b[i])
	}
	c := (t - 1) / 2
	c = math.Max(-1, math.Min(1, c))
	return math.Acos(c) * 180 / math.Pi
}

func scanRotations() []rot {
	start := time.Now()
	regs := writableRegions()
	var total uintptr
	var readTime time.Duration
	out := make([]rot, 0, 1<<16)
	const chunk = 16 << 20
	buf := make([]byte, chunk+64)
	for _, r := range regs {
		total += r.size
		for off := uintptr(0); off < r.size; off += chunk {
			n := min(uintptr(chunk+64), r.size-off)
			b := buf[:n]
			t := time.Now()
			ok := readMem(r.base+off, b)
			readTime += time.Since(t)
			if !ok {
				continue
			}
			words := unsafe.Slice((*uint32)(unsafe.Pointer(&b[0])), len(b)/4)
			limit := int(min(uintptr(chunk), n)) / 4
			for i := 0; i+3 <= limit; i++ {
				// cheap filters: 1e-4 <= |x| <= 1.001, then row 0 has unit length
				w := words[i] & 0x7fffffff
				if w < 0x38d1b717 || w > 0x3f8020c5 {
					continue
				}
				x := math.Float32frombits(words[i])
				y := math.Float32frombits(words[i+1])
				z := math.Float32frombits(words[i+2])
				if n := x*x + y*y + z*z; n < 0.998 || n > 1.002 {
					continue
				}
				for _, s := range [2]int{16, 12} {
					if m, ok := matrixAt(b, i*4, s); ok {
						if len(out) < maxCandidates {
							out = append(out, rot{r.base + off + uintptr(i*4), uint8(s), pack(m)})
						}
						break
					}
				}
			}
		}
	}
	logf("scan: %d regions, %d MiB, %d rotations in %v (read %v)", len(regs), total>>20, len(out), time.Since(start).Round(time.Millisecond), readTime.Round(time.Millisecond))
	return out
}

type moved struct {
	rot
	angle float64
	now   [16]float32
}

// compareRotations re-reads candidates and returns those that rotated
// between lo and hi degrees and are still orthonormal.
func compareRotations(cands []rot, lo, hi float64) []moved {
	sort.Slice(cands, func(i, j int) bool { return cands[i].addr < cands[j].addr })
	var out []moved
	buf := make([]byte, 64)
	for _, c := range cands {
		if !readMem(c.addr, buf) {
			continue
		}
		m, ok := matrixAt(buf, 0, int(c.stride))
		if !ok {
			continue
		}
		a := angleBetween(c.m, m)
		if a < lo || a > hi {
			continue
		}
		mv := moved{rot: c, angle: a}
		for k := range 16 {
			mv.now[k] = f32(buf, k*4)
		}
		out = append(out, mv)
	}
	return out
}

// rereadRotations returns the current packed rotation of each candidate,
// with ok=false where it is no longer a rotation.
func rereadRotations(cands []rot) (now [][9]int16, ok []bool) {
	now = make([][9]int16, len(cands))
	ok = make([]bool, len(cands))
	buf := make([]byte, 64)
	for i, c := range cands {
		if !readMem(c.addr, buf) {
			continue
		}
		if m, good := matrixAt(buf, 0, int(c.stride)); good {
			now[i], ok[i] = pack(m), true
		}
	}
	return now, ok
}

func unpack(p [9]int16) (m [9]float32) {
	for i, v := range p {
		m[i] = float32(v) / 32767
	}
	return m
}
