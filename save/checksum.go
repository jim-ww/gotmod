// Package save reads and writes Ghost of Tsushima save files.
package save

import (
	"encoding/binary"
	"errors"
)

const headerSize = 16

var ErrShort = errors.New("save: file too short")

// Checksum computes the header checksum stored at offset 8:
// version + file size + sum of all bytes from offset 12.
func Checksum(b []byte) (uint32, error) {
	if len(b) < headerSize {
		return 0, ErrShort
	}
	s := binary.LittleEndian.Uint32(b) + uint32(len(b))
	for _, c := range b[12:] {
		s += uint32(c)
	}
	return s, nil
}

// Verify reports whether the stored checksum and size match the contents.
func Verify(b []byte) (bool, error) {
	s, err := Checksum(b)
	if err != nil {
		return false, err
	}
	return s == binary.LittleEndian.Uint32(b[8:]) &&
		binary.LittleEndian.Uint32(b[4:]) == uint32(len(b)), nil
}

// Fix updates the size and checksum fields in place.
func Fix(b []byte) error {
	if len(b) < headerSize {
		return ErrShort
	}
	binary.LittleEndian.PutUint32(b[4:], uint32(len(b)))
	s, _ := Checksum(b)
	binary.LittleEndian.PutUint32(b[8:], s)
	return nil
}
