package save

import (
	"bytes"
	"errors"
)

// ngPlusAnchor is two consecutive 0xBADBAD13 sync markers. The byte just
// before their first occurrence is the NG+ flag: 1 in every save of a real
// NG+ run, 0 in first-playthrough saves.
var ngPlusAnchor = []byte{0x13, 0xad, 0xdb, 0xba, 0x13, 0xad, 0xdb, 0xba}

var ErrNoNGPlusFlag = errors.New("save: NG+ flag anchor not found")

func ngPlusOffset(b []byte) (int, error) {
	i := bytes.Index(b[headerSize:], ngPlusAnchor)
	if i < 1 {
		return 0, ErrNoNGPlusFlag
	}
	off := headerSize + i - 1
	if b[off] > 1 {
		return 0, errors.New("save: NG+ flag byte is not 0 or 1")
	}
	return off, nil
}

// NGPlus reports whether the save is flagged as a New Game+ playthrough.
func NGPlus(b []byte) (bool, error) {
	off, err := ngPlusOffset(b)
	if err != nil {
		return false, err
	}
	return b[off] == 1, nil
}

// SetNGPlus sets the NG+ flag and re-signs the save in place.
func SetNGPlus(b []byte, on bool) error {
	off, err := ngPlusOffset(b)
	if err != nil {
		return err
	}
	b[off] = 0
	if on {
		b[off] = 1
	}
	return Fix(b)
}
