// Command xref finds strings in a PE image, the code and data that
// reference them, and disassembles around each reference.
package main

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"flag"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/arch/x86/x86asm"
)

type image struct {
	base uint64
	secs []*pe.Section
	data map[*pe.Section][]byte
}

func load(path string) (*image, error) {
	f, err := pe.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	oh, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	if !ok {
		return nil, fmt.Errorf("not PE32+")
	}
	im := &image{base: oh.ImageBase, data: map[*pe.Section][]byte{}}
	for _, s := range f.Sections {
		d, err := s.Data()
		if err != nil {
			return nil, err
		}
		im.secs = append(im.secs, s)
		im.data[s] = d
	}
	return im, nil
}

func (im *image) va(s *pe.Section, off int) uint64 {
	return im.base + uint64(s.VirtualAddress) + uint64(off)
}

func (im *image) at(va uint64) (*pe.Section, int) {
	for _, s := range im.secs {
		lo := im.base + uint64(s.VirtualAddress)
		if va >= lo && va < lo+uint64(len(im.data[s])) {
			return s, int(va - lo)
		}
	}
	return nil, 0
}

func (im *image) sec(name string) *pe.Section {
	for _, s := range im.secs {
		if s.Name == name {
			return s
		}
	}
	return nil
}

// strVAs returns VAs of NUL-terminated exact matches of str.
func (im *image) strVAs(str string) []uint64 {
	var out []uint64
	needle := append([]byte(str), 0)
	for _, s := range im.secs {
		d := im.data[s]
		for i := 0; ; {
			j := bytes.Index(d[i:], needle)
			if j < 0 {
				break
			}
			p := i + j
			if p == 0 || d[p-1] == 0 {
				out = append(out, im.va(s, p))
			}
			i = p + 1
		}
	}
	return out
}

// codeRefs finds rip-relative rel32 operands in .text that resolve to target.
func (im *image) codeRefs(target uint64) []uint64 {
	t := im.sec(".text")
	d := im.data[t]
	var out []uint64
	for i := 0; i+4 <= len(d); i++ {
		rel := int32(binary.LittleEndian.Uint32(d[i:]))
		next := im.va(t, i+4)
		if uint64(int64(next)+int64(rel)) == target {
			// confirm by decoding an instruction that ends at i+4
			for back := 2; back <= 7 && i-back >= 0; back++ {
				inst, err := x86asm.Decode(d[i-back:], 64)
				if err == nil && inst.Len == back+4 {
					out = append(out, im.va(t, i-back))
					break
				}
			}
		}
	}
	return out
}

// dataRefs finds absolute 8-byte pointers to target in non-code sections.
func (im *image) dataRefs(target uint64) []uint64 {
	var out []uint64
	var pat [8]byte
	binary.LittleEndian.PutUint64(pat[:], target)
	for _, s := range im.secs {
		if s.Name == ".text" {
			continue
		}
		d := im.data[s]
		for i := 0; ; {
			j := bytes.Index(d[i:], pat[:])
			if j < 0 {
				break
			}
			out = append(out, im.va(s, i+j))
			i += j + 1
		}
	}
	return out
}

func (im *image) disasm(va uint64, n int) {
	s, off := im.at(va)
	if s == nil {
		return
	}
	d := im.data[s]
	for range n {
		inst, err := x86asm.Decode(d[off:], 64)
		if err != nil {
			fmt.Printf("  %x: ??\n", im.va(s, off))
			off++
			continue
		}
		pc := im.va(s, off)
		txt := x86asm.IntelSyntax(inst, pc, nil)
		fmt.Printf("  %x: %s%s\n", pc, txt, im.annot(inst, pc))
		off += inst.Len
	}
}

// annot shows the string a rip-relative memory operand points at, if any.
func (im *image) annot(inst x86asm.Inst, pc uint64) string {
	for _, a := range inst.Args {
		m, ok := a.(x86asm.Mem)
		if !ok || m.Base != x86asm.RIP {
			continue
		}
		t := uint64(int64(pc) + int64(inst.Len) + m.Disp)
		if s, off := im.at(t); s != nil && s.Name != ".text" {
			d := im.data[s][off:]
			if e := bytes.IndexByte(d, 0); e > 2 && e < 100 && printable(d[:e]) {
				return fmt.Sprintf("   ; %q", d[:e])
			}
			return fmt.Sprintf("   ; [%x]", t)
		}
	}
	return ""
}

func printable(b []byte) bool {
	for _, c := range b {
		if c < 0x20 || c > 0x7e {
			return false
		}
	}
	return true
}

func main() {
	exe := flag.String("exe", "../GhostOfTsushima.exe", "PE image")
	before := flag.Int("before", 12, "instructions to show before a code ref (approximate)")
	after := flag.Int("after", 24, "instructions to show after")
	dis := flag.String("dis", "", "disassemble at hex VA instead of searching")
	pairs := flag.Bool("pairs", false, "print (string, imm64) pairs from static descriptor initializers")
	refs := flag.String("refs", "", "list code refs to hex VA range lo-hi")
	fn := flag.String("func", "", "disassemble the whole function containing hex VA (int3-padding bounded)")
	callers := flag.Bool("strcalls", false, "rank call targets that take a string literal in rcx")
	flag.Parse()
	im, err := load(*exe)
	if err != nil {
		log.Fatal(err)
	}
	if *refs != "" {
		a, b, _ := strings.Cut(*refs, "-")
		lo, _ := strconv.ParseUint(a, 16, 64)
		hi, _ := strconv.ParseUint(b, 16, 64)
		if hi == 0 {
			hi = lo
		}
		im.rangeRefs(lo, hi)
		return
	}
	if *fn != "" {
		va, err := strconv.ParseUint(*fn, 16, 64)
		if err != nil {
			log.Fatal(err)
		}
		im.function(va)
		return
	}
	if *callers {
		im.strCalls()
		return
	}
	if *pairs {
		im.pairs()
		return
	}
	if *dis != "" {
		va, err := strconv.ParseUint(*dis, 16, 64)
		if err != nil {
			log.Fatal(err)
		}
		im.disasm(va, *after)
		return
	}
	for _, str := range flag.Args() {
		for _, sva := range im.strVAs(str) {
			fmt.Printf("== %q at %x\n", str, sva)
			for _, r := range im.dataRefs(sva) {
				s, off := im.at(r)
				d := im.data[s]
				fmt.Printf(" data ref %x (%s):", r, s.Name)
				for k := -2; k <= 3; k++ {
					if o := off + k*8; o >= 0 && o+8 <= len(d) {
						fmt.Printf(" %x", binary.LittleEndian.Uint64(d[o:]))
					}
				}
				fmt.Println()
			}
			for _, r := range im.codeRefs(sva) {
				fmt.Printf(" code ref %x\n", r)
				im.disasm(r-uint64(*before*4), *before+*after)
			}
		}
	}
}

// pairs sweeps .text for "lea reg, [rip+string]" followed shortly by
// "mov reg, imm64" and prints both. Static descriptors store a name next
// to its precomputed hash this way.
func (im *image) pairs() {
	t := im.sec(".text")
	d := im.data[t]
	var last string
	dist := 99
	for off := 0; off < len(d); {
		inst, err := x86asm.Decode(d[off:], 64)
		if err != nil {
			off++
			continue
		}
		pc := im.va(t, off)
		off += inst.Len
		dist++
		switch inst.Op {
		case x86asm.LEA:
			if m, ok := inst.Args[1].(x86asm.Mem); ok && m.Base == x86asm.RIP {
				if s, o := im.at(uint64(int64(pc) + int64(inst.Len) + m.Disp)); s != nil && s.Name == ".rdata" {
					b := im.data[s][o:]
					if e := bytes.IndexByte(b, 0); e > 0 && e < 128 && printable(b[:e]) {
						last, dist = string(b[:e]), 0
					}
				}
			}
		case x86asm.MOV:
			if imm, ok := inst.Args[1].(x86asm.Imm); ok && inst.Len == 10 && dist <= 4 && last != "" {
				fmt.Printf("%016x %s\n", uint64(imm), last)
				last = ""
			}
		}
	}
}

// strCalls ranks functions called within a few instructions after
// "lea rcx, [rip+string]".
func (im *image) strCalls() {
	t := im.sec(".text")
	d := im.data[t]
	count := map[uint64]int{}
	sample := map[uint64]string{}
	var last string
	dist := 99
	for off := 0; off < len(d); {
		inst, err := x86asm.Decode(d[off:], 64)
		if err != nil {
			off++
			continue
		}
		pc := im.va(t, off)
		off += inst.Len
		dist++
		switch inst.Op {
		case x86asm.LEA:
			if r, ok := inst.Args[0].(x86asm.Reg); ok && r == x86asm.RCX {
				if m, ok := inst.Args[1].(x86asm.Mem); ok && m.Base == x86asm.RIP {
					if s, o := im.at(uint64(int64(pc) + int64(inst.Len) + m.Disp)); s != nil && s.Name == ".rdata" {
						b := im.data[s][o:]
						if e := bytes.IndexByte(b, 0); e > 0 && e < 128 && printable(b[:e]) {
							last, dist = string(b[:e]), 0
						}
					}
				}
			}
		case x86asm.CALL:
			if rel, ok := inst.Args[0].(x86asm.Rel); ok && dist <= 2 && last != "" {
				tgt := uint64(int64(pc) + int64(inst.Len) + int64(rel))
				count[tgt]++
				sample[tgt] = last
				last = ""
			}
		}
	}
	type kv struct {
		va uint64
		n  int
	}
	var all []kv
	for k, v := range count {
		all = append(all, kv{k, v})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].n > all[j].n })
	for _, e := range all[:min(40, len(all))] {
		fmt.Printf("%x %6d  e.g. %q\n", e.va, e.n, sample[e.va])
	}
}

// function disassembles from the int3 padding before va to the padding
// after the last instruction reachable by linear sweep.
func (im *image) function(va uint64) {
	t := im.sec(".text")
	d := im.data[t]
	_, off := im.at(va)
	start := off
	for start > 1 && !(d[start-1] == 0xcc && d[start-2] == 0xcc) {
		start--
	}
	for o := start; o < len(d); {
		if d[o] == 0xcc && o+1 < len(d) && d[o+1] == 0xcc {
			break
		}
		inst, err := x86asm.Decode(d[o:], 64)
		if err != nil {
			fmt.Printf("  %x: ??\n", im.va(t, o))
			o++
			continue
		}
		pc := im.va(t, o)
		fmt.Printf("  %x: %s%s\n", pc, x86asm.IntelSyntax(inst, pc, nil), im.annot(inst, pc))
		o += inst.Len
	}
}

// rangeRefs prints rip-relative code refs and absolute data pointers into [lo, hi].
func (im *image) rangeRefs(lo, hi uint64) {
	t := im.sec(".text")
	d := im.data[t]
	for i := 0; i+4 <= len(d); i++ {
		tgt := uint64(int64(im.va(t, i+4)) + int64(int32(binary.LittleEndian.Uint32(d[i:]))))
		if tgt < lo || tgt > hi {
			continue
		}
		for back := 2; back <= 7 && i-back >= 0; back++ {
			inst, err := x86asm.Decode(d[i-back:], 64)
			if err == nil && inst.Len >= back+4 && inst.Len <= back+8 {
				pc := im.va(t, i-back)
				// accept only if the rel32 is the memory displacement
				ok := false
				for _, a := range inst.Args {
					if m, isMem := a.(x86asm.Mem); isMem && m.Base == x86asm.RIP && uint64(int64(pc)+int64(inst.Len)+m.Disp) == tgt {
						ok = true
					}
				}
				if ok {
					fmt.Printf("code %x -> %x: %s\n", pc, tgt, x86asm.IntelSyntax(inst, pc, nil))
					break
				}
			}
		}
	}
	for _, s := range im.secs {
		if s.Name == ".text" {
			continue
		}
		dd := im.data[s]
		for i := 0; i+8 <= len(dd); i += 8 {
			if v := binary.LittleEndian.Uint64(dd[i:]); v >= lo && v <= hi {
				fmt.Printf("data %x (%s) -> %x\n", im.va(s, i), s.Name, v)
			}
		}
	}
}
