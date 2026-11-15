package main

import (
	"errors"
	"fmt"
	"os"

	"gotmod/atomicfile"
	"gotmod/save"
)

func saveInfo(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	ok, err := save.Verify(b)
	if err != nil {
		return err
	}
	ng := "unknown"
	if on, err := save.NGPlus(b); err == nil {
		ng = fmt.Sprint(on)
	}
	fmt.Printf("%s: size=%d checksum_ok=%v ngplus=%s\n", path, len(b), ok, ng)
	return nil
}

// saveNGPlus writes a copy of in with the NG+ flag set to on. It never
// overwrites an existing file.
func saveNGPlus(in, out string, on bool) error {
	b, err := os.ReadFile(in)
	if err != nil {
		return err
	}
	if ok, err := save.Verify(b); err != nil || !ok {
		return fmt.Errorf("%s: checksum mismatch, refusing to edit", in)
	}
	if err := save.SetNGPlus(b, on); err != nil {
		return err
	}
	if ok, _ := save.Verify(b); !ok {
		return errors.New("edited save failed verification")
	}
	if _, err := os.Stat(out); err == nil {
		return fmt.Errorf("%s exists, refusing to overwrite", out)
	}
	return atomicfile.WriteFile(out, b, 0o644)
}
