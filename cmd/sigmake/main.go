// Command sigmake builds unique byte patterns (sig.Sig) for addresses in a
// PE image, wildcarding branch targets and rip-relative displacements so the
// patterns survive code moving between game builds.
//
//	sigmake [-exe path] name=rva ...
//
// rva forms (hex):
//
//	7ec160          pattern starts at the address
//	674381@67437c   pattern starts at 67437c, address is 5 bytes in
//	ref:1edbe48     a data address: pattern at the shortest unique
//	                instruction that references it rip-relatively
package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"log"
	"strconv"
	"strings"

	"gotmod/sig"

	"golang.org/x/arch/x86/x86asm"
)

const (
	minLen = 16
	maxLen = 64
)

func main() {
	exe := flag.String("exe", "../GhostOfTsushima.exe", "PE image")
	flag.Parse()
	code, err := sig.FromFile(*exe)
	if err != nil {
		log.Fatal(err)
	}
	for _, arg := range flag.Args() {
		name, spec, ok := strings.Cut(arg, "=")
		if !ok {
			log.Fatalf("bad argument %q", arg)
		}
		s, err := build(code, name, spec)
		if err != nil {
			log.Fatalf("%s: %v", name, err)
		}
		got, err := code.Resolve(s)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("{Name: %q, Pat: %q", s.Name, s.Pat)
		if s.Off != 0 {
			fmt.Printf(", Off: %d", s.Off)
		}
		if s.Rel {
			fmt.Printf(", Rel: true, End: %d", s.End)
		}
		fmt.Printf("}, // %x\n", got)
	}
}

func hex(s string) (uint64, error) { return strconv.ParseUint(strings.TrimPrefix(s, "0x"), 16, 64) }

func build(code sig.Code, name, spec string) (sig.Sig, error) {
	if t, ok := strings.CutPrefix(spec, "ref:"); ok {
		target, err := hex(t)
		if err != nil {
			return sig.Sig{}, err
		}
		return buildRef(code, name, target)
	}
	addrS, startS, hasStart := strings.Cut(spec, "@")
	addr, err := hex(addrS)
	if err != nil {
		return sig.Sig{}, err
	}
	start := addr
	if hasStart {
		if start, err = hex(startS); err != nil {
			return sig.Sig{}, err
		}
	}
	pat, err := grow(code, start)
	if err != nil {
		return sig.Sig{}, err
	}
	return sig.Sig{Name: name, Pat: pat, Off: int(addr - start)}, nil
}

// buildRef picks the shortest unique pattern among the instructions that
// reference target.
func buildRef(code sig.Code, name string, target uint64) (sig.Sig, error) {
	var best sig.Sig
	n := 0
	for _, at := range refs(code, target) {
		inst, err := x86asm.Decode(code.Data[at:], 64)
		if err != nil || inst.PCRel != 4 {
			continue
		}
		pat, err := grow(code, code.RVA+uint64(at))
		if err != nil {
			continue
		}
		s := sig.Sig{Name: name, Pat: pat, Off: inst.PCRelOff, Rel: true, End: inst.Len}
		if best.Pat == "" || len(pat) < len(best.Pat) {
			best = s
		}
		if n++; n >= 200 {
			break
		}
	}
	if best.Pat == "" {
		return best, fmt.Errorf("no unique reference to %x", target)
	}
	return best, nil
}

// refs returns offsets of instructions whose rip-relative rel32 resolves to
// target.
func refs(code sig.Code, target uint64) []int {
	var out []int
	d := code.Data
	for i := 0; i+4 <= len(d); i++ {
		rel := int64(int32(binary.LittleEndian.Uint32(d[i:])))
		// the instruction ends 0, 1, 2 or 4 bytes (an immediate) after rel32
		d0 := int64(target) - (int64(code.RVA) + int64(i+4) + rel)
		if d0 != 0 && d0 != 1 && d0 != 2 && d0 != 4 {
			continue
		}
		for back := 2; back <= 7 && i-back >= 0; back++ {
			inst, err := x86asm.Decode(d[i-back:], 64)
			if err != nil || inst.PCRel != 4 || inst.PCRelOff != back || int64(inst.Len) != int64(back+4)+d0 {
				continue
			}
			// include a REX prefix the shortest decode left out
			if i-back-1 >= 0 && d[i-back-1]&0xf0 == 0x40 {
				if in2, err := x86asm.Decode(d[i-back-1:], 64); err == nil && in2.PCRelOff == back+1 && in2.Len == inst.Len+1 {
					back++
				}
			}
			out = append(out, i-back)
			break
		}
	}
	return out
}

// grow appends whole instructions from rva until the pattern is unique.
func grow(code sig.Code, rva uint64) (string, error) {
	at := int(rva - code.RVA)
	if at < 0 || at >= len(code.Data) {
		return "", fmt.Errorf("%x is outside .text", rva)
	}
	var parts []string
	for i := at; i-at < maxLen; {
		inst, err := x86asm.Decode(code.Data[i:], 64)
		if err != nil {
			return "", fmt.Errorf("decode at %x: %v", code.RVA+uint64(i), err)
		}
		for k := range inst.Len {
			if inst.PCRel > 0 && k >= inst.PCRelOff && k < inst.PCRelOff+inst.PCRel {
				parts = append(parts, "??")
			} else {
				parts = append(parts, fmt.Sprintf("%02x", code.Data[i+k]))
			}
		}
		i += inst.Len
		if i-at < minLen {
			continue
		}
		pat := strings.Join(parts, " ")
		p, err := sig.Compile(pat)
		if err != nil {
			continue
		}
		if m := p.Find(code.Data, 2); len(m) == 1 {
			return pat, nil
		}
	}
	return "", fmt.Errorf("no unique pattern within %d bytes at %x", maxLen, rva)
}
