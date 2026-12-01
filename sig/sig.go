// Package sig finds game code by byte patterns instead of fixed addresses,
// so mods keep working when a game update moves code around.
//
// A pattern is hex bytes separated by spaces, with ?? for any byte:
// "48 8b 05 ?? ?? ?? ?? 48 85 c0". It must match exactly once in .text.
package sig

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Sig locates one address.
type Sig struct {
	Name string
	Pat  string
	// Off is the address's offset from the match. With Rel, the address is
	// instead the target of the rel32 at match+Off, relative to match+End
	// (the end of the instruction holding it).
	Off int
	Rel bool
	End int
}

// Pattern is a compiled pattern.
type Pattern struct {
	b, mask []byte // mask 0xff = fixed byte, 0 = any
	anchor  int    // start of the longest fixed run
	alen    int
}

func Compile(s string) (*Pattern, error) {
	p := &Pattern{}
	for _, f := range strings.Fields(s) {
		if f == "??" || f == "?" {
			p.b, p.mask = append(p.b, 0), append(p.mask, 0)
			continue
		}
		v, err := strconv.ParseUint(f, 16, 8)
		if err != nil {
			return nil, fmt.Errorf("pattern %q: bad byte %q", s, f)
		}
		p.b, p.mask = append(p.b, byte(v)), append(p.mask, 0xff)
	}
	for i := 0; i < len(p.b); {
		if p.mask[i] == 0 {
			i++
			continue
		}
		j := i
		for j < len(p.b) && p.mask[j] != 0 {
			j++
		}
		if j-i > p.alen {
			p.anchor, p.alen = i, j-i
		}
		i = j
	}
	if p.alen == 0 {
		return nil, fmt.Errorf("pattern %q has no fixed bytes", s)
	}
	return p, nil
}

func (p *Pattern) Len() int { return len(p.b) }

// FixedPrefix reports whether the first n bytes have no wildcards.
func (p *Pattern) FixedPrefix(n int) bool {
	if n > len(p.mask) {
		return false
	}
	for _, m := range p.mask[:n] {
		if m == 0 {
			return false
		}
	}
	return true
}

// MatchAt reports whether p matches d[i:].
func (p *Pattern) MatchAt(d []byte, i int) bool {
	if i < 0 || i+len(p.b) > len(d) {
		return false
	}
	for k, m := range p.mask {
		if d[i+k]&m != p.b[k] {
			return false
		}
	}
	return true
}

// Find returns the offsets of up to max matches in d (max <= 0: all).
func (p *Pattern) Find(d []byte, max int) []int {
	var out []int
	a := p.b[p.anchor : p.anchor+p.alen]
	for i := p.anchor; ; {
		j := bytes.Index(d[i:], a)
		if j < 0 {
			return out
		}
		at := i + j - p.anchor
		if p.MatchAt(d, at) {
			out = append(out, at)
			if max > 0 && len(out) >= max {
				return out
			}
		}
		i += j + 1
	}
}

// Code is an image's code section.
type Code struct {
	Data []byte
	RVA  uint64 // RVA of Data[0]
}

// Resolve returns the RVA s points to.
func (c Code) Resolve(s Sig) (uint64, error) {
	p, err := Compile(s.Pat)
	if err != nil {
		return 0, err
	}
	m := p.Find(c.Data, 2)
	switch len(m) {
	case 0:
		return 0, fmt.Errorf("%s: pattern not found", s.Name)
	case 1:
	default:
		return 0, fmt.Errorf("%s: pattern matches more than once", s.Name)
	}
	at := m[0]
	if !s.Rel {
		return c.RVA + uint64(at+s.Off), nil
	}
	if at+s.Off+4 > len(c.Data) {
		return 0, fmt.Errorf("%s: rel32 out of range", s.Name)
	}
	rel := int64(int32(binary.LittleEndian.Uint32(c.Data[at+s.Off:])))
	return uint64(int64(c.RVA) + int64(at+s.End) + rel), nil
}

// ResolveAll resolves every sig; failed ones are missing from the map and
// reported in the joined error.
func (c Code) ResolveAll(sigs []Sig) (map[string]uint64, error) {
	out := map[string]uint64{}
	var errs []error
	for _, s := range sigs {
		v, err := c.Resolve(s)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out[s.Name] = v
	}
	return out, errors.Join(errs...)
}

// FromFile reads the .text section of a PE file.
func FromFile(path string) (Code, error) {
	f, err := pe.Open(path)
	if err != nil {
		return Code{}, err
	}
	defer f.Close()
	s := f.Section(".text")
	if s == nil {
		return Code{}, fmt.Errorf("%s: no .text section", path)
	}
	d, err := s.Data()
	if err != nil {
		return Code{}, err
	}
	if uint32(len(d)) > s.VirtualSize {
		d = d[:s.VirtualSize]
	}
	return Code{Data: d, RVA: uint64(s.VirtualAddress)}, nil
}

var patternRE = regexp.MustCompile(`(?:[0-9a-f?]{2} ){4,}[0-9a-f?]{2}\x00`)

// PatternsIn returns the patterns stored as C strings in a binary, such as
// the ones a plugin DLL lists for the host.
func PatternsIn(b []byte) []string {
	var out []string
	for _, m := range patternRE.FindAll(b, -1) {
		out = append(out, string(m[:len(m)-1]))
	}
	return out
}
