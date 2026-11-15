package save

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestFixVerify(t *testing.T) {
	b := make([]byte, 64)
	binary.LittleEndian.PutUint32(b, 334)
	for i := 16; i < len(b); i++ {
		b[i] = byte(i * 7)
	}
	if ok, _ := Verify(b); ok {
		t.Fatal("unsigned buffer verified")
	}
	if err := Fix(b); err != nil {
		t.Fatal(err)
	}
	if ok, _ := Verify(b); !ok {
		t.Fatal("fixed buffer did not verify")
	}
	b[40]++
	if ok, _ := Verify(b); ok {
		t.Fatal("modified buffer verified")
	}
}

// TestRealSaves checks saves in $GOT_SAVES, if set.
func TestRealSaves(t *testing.T) {
	dir := os.Getenv("GOT_SAVES")
	if dir == "" {
		t.Skip("GOT_SAVES not set")
	}
	n := 0
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(p) != ".sav" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := Verify(b); !ok || err != nil {
			t.Errorf("%s: verify failed (%v)", p, err)
		}
		n++
		return nil
	})
	t.Logf("verified %d saves", n)
}
