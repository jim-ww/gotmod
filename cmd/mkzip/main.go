// mkzip writes a zip of files, each stored under its base name, with fixed
// timestamps so the same inputs give the same archive.
//
//	go run ./cmd/mkzip out.zip file...
package main

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"gotmod/atomicfile"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: mkzip out.zip file...")
		os.Exit(2)
	}
	err := atomicfile.Write(os.Args[1], 0o644, func(w io.Writer) error {
		z := zip.NewWriter(w)
		for _, p := range os.Args[2:] {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			h := &zip.FileHeader{Name: filepath.Base(p), Method: zip.Deflate, Modified: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
			h.SetMode(0o644)
			f, err := z.CreateHeader(h)
			if err != nil {
				return err
			}
			if _, err := f.Write(b); err != nil {
				return err
			}
		}
		return z.Close()
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
