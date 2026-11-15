package main

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"io"
	"strings"
)

type psarcEntry struct {
	Name   string
	Block  uint32
	USize  uint64
	Offset uint64
}

type psarc struct {
	r          io.ReaderAt
	Comp       string
	BlockSize  uint32
	Flags      uint32
	Entries    []psarcEntry
	blockSizes []uint32
}

func readPSARC(r io.ReaderAt) (*psarc, error) {
	var h [32]byte
	if _, err := r.ReadAt(h[:], 0); err != nil {
		return nil, err
	}
	if string(h[:4]) != "PSAR" {
		return nil, fmt.Errorf("not a PSARC (magic %q)", h[:4])
	}
	be := binary.BigEndian
	tocLen := be.Uint32(h[12:])
	entSize := be.Uint32(h[16:])
	n := be.Uint32(h[20:])
	p := &psarc{r: r, Comp: string(h[8:12]), BlockSize: be.Uint32(h[24:]), Flags: be.Uint32(h[28:])}
	toc := make([]byte, tocLen-32)
	if _, err := r.ReadAt(toc, 32); err != nil {
		return nil, err
	}
	for i := range int(n) {
		e := toc[i*int(entSize):]
		p.Entries = append(p.Entries, psarcEntry{
			Block:  be.Uint32(e[16:]),
			USize:  uint40(e[20:]),
			Offset: uint40(e[25:]),
		})
	}
	// block size table width depends on block size
	w := 2
	if p.BlockSize > 1<<16 {
		w = 3
	}
	if p.BlockSize > 1<<24 {
		w = 4
	}
	for b := toc[int(n)*int(entSize):]; len(b) >= w; b = b[w:] {
		var v uint32
		for k := range w {
			v = v<<8 | uint32(b[k])
		}
		p.blockSizes = append(p.blockSizes, v)
	}
	if n > 0 {
		man, err := p.Read(0)
		if err != nil {
			return nil, fmt.Errorf("manifest: %w", err)
		}
		names := strings.FieldsFunc(string(man), func(r rune) bool { return r == 0 || r == '\n' })
		p.Entries[0].Name = "<manifest>"
		for i := 1; i < len(p.Entries) && i-1 < len(names); i++ {
			p.Entries[i].Name = names[i-1]
		}
	}
	return p, nil
}

func uint40(b []byte) uint64 {
	return uint64(b[0])<<32 | uint64(binary.BigEndian.Uint32(b[1:]))
}

// Read returns the decompressed contents of entry i.
func (p *psarc) Read(i int) ([]byte, error) {
	e := p.Entries[i]
	out := make([]byte, 0, e.USize)
	off := int64(e.Offset)
	for b := e.Block; uint64(len(out)) < e.USize; b++ {
		if int(b) >= len(p.blockSizes) {
			return nil, fmt.Errorf("block index %d out of range", b)
		}
		cs := int64(p.blockSizes[b])
		if cs == 0 {
			cs = int64(p.BlockSize)
		}
		remain := e.USize - uint64(len(out))
		buf := make([]byte, cs)
		if _, err := p.r.ReadAt(buf, off); err != nil && err != io.EOF {
			return nil, err
		}
		off += cs
		if uint64(cs) == remain || cs == int64(p.BlockSize) || !(len(buf) > 1 && buf[0] == 0x78) {
			out = append(out, buf[:min(uint64(cs), remain)]...)
			continue
		}
		zr, err := zlib.NewReader(bytes.NewReader(buf))
		if err != nil {
			return nil, err
		}
		d, err := io.ReadAll(zr)
		if err != nil {
			return nil, err
		}
		out = append(out, d...)
	}
	return out, nil
}
