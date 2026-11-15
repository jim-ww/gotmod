package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
)

// dsarChunk is one entry of the DSAR chunk table.
type dsarChunk struct {
	UOff, COff uint64
	USize      uint32
	CSize      uint32
	Codec      uint8
}

const (
	codecStored  = 0
	codecLZ4     = 3
	codecPadding = 254
)

// archive is a random-access view over either a DSAR-wrapped or a raw file.
type archive struct {
	f      *os.File
	chunks []dsarChunk // nil for raw files
	size   int64
	cache  map[int][]byte
}

func openArchive(path string) (*archive, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	a := &archive{f: f, cache: map[int][]byte{}}
	var hdr [32]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		f.Close()
		return nil, err
	}
	if string(hdr[:4]) != "DSAR" {
		st, err := f.Stat()
		if err != nil {
			f.Close()
			return nil, err
		}
		a.size = st.Size()
		return a, nil
	}
	n := binary.LittleEndian.Uint32(hdr[8:])
	a.size = int64(binary.LittleEndian.Uint64(hdr[16:]))
	tbl := make([]byte, 32*int(n))
	if _, err := io.ReadFull(f, tbl); err != nil {
		f.Close()
		return nil, err
	}
	for i := range int(n) {
		e := tbl[i*32:]
		a.chunks = append(a.chunks, dsarChunk{
			UOff:  binary.LittleEndian.Uint64(e),
			COff:  binary.LittleEndian.Uint64(e[8:]),
			USize: binary.LittleEndian.Uint32(e[16:]),
			CSize: binary.LittleEndian.Uint32(e[20:]),
			Codec: e[24],
		})
	}
	return a, nil
}

func (a *archive) Close() error { return a.f.Close() }

func (a *archive) chunk(i int) ([]byte, error) {
	if b, ok := a.cache[i]; ok {
		return b, nil
	}
	c := a.chunks[i]
	raw := make([]byte, c.CSize)
	if _, err := a.f.ReadAt(raw, int64(c.COff)); err != nil {
		return nil, err
	}
	var out []byte
	switch c.Codec {
	case codecStored:
		out = raw
	case codecLZ4:
		var err error
		if out, err = lz4Block(raw, int(c.USize)); err != nil {
			return nil, fmt.Errorf("chunk %d: %w", i, err)
		}
	case codecPadding:
		out = make([]byte, c.USize)
	default:
		return nil, fmt.Errorf("chunk %d: unknown codec %d", i, c.Codec)
	}
	if len(a.cache) > 64 {
		clear(a.cache)
	}
	a.cache[i] = out
	return out, nil
}

// ReadAt reads from the decompressed stream.
func (a *archive) ReadAt(p []byte, off int64) (int, error) {
	if a.chunks == nil {
		return a.f.ReadAt(p, off)
	}
	n := 0
	for i, c := range a.chunks {
		if n == len(p) {
			break
		}
		cur := off + int64(n)
		if int64(c.UOff)+int64(c.USize) <= cur || int64(c.UOff) > cur {
			continue
		}
		b, err := a.chunk(i)
		if err != nil {
			return n, err
		}
		n += copy(p[n:], b[cur-int64(c.UOff):])
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func lz4Block(src []byte, usize int) ([]byte, error) {
	dst := make([]byte, 0, usize)
	i := 0
	for i < len(src) {
		tok := src[i]
		i++
		l := int(tok >> 4)
		if l == 15 {
			for i < len(src) {
				b := src[i]
				i++
				l += int(b)
				if b != 255 {
					break
				}
			}
		}
		if i+l > len(src) {
			return nil, fmt.Errorf("lz4: literal overrun")
		}
		dst = append(dst, src[i:i+l]...)
		i += l
		if i >= len(src) {
			break
		}
		if i+2 > len(src) {
			return nil, fmt.Errorf("lz4: truncated offset")
		}
		off := int(src[i]) | int(src[i+1])<<8
		i += 2
		m := int(tok & 15)
		if m == 15 {
			for i < len(src) {
				b := src[i]
				i++
				m += int(b)
				if b != 255 {
					break
				}
			}
		}
		m += 4
		s := len(dst) - off
		if off == 0 || s < 0 {
			return nil, fmt.Errorf("lz4: bad offset")
		}
		for k := range m {
			dst = append(dst, dst[s+k])
		}
	}
	if len(dst) != usize {
		return nil, fmt.Errorf("lz4: got %d bytes, want %d", len(dst), usize)
	}
	return dst, nil
}
