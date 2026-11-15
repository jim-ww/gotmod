package save

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSetNGPlusRoundTrip(t *testing.T) {
	dir := os.Getenv("GOT_SAVES")
	if dir == "" {
		t.Skip("GOT_SAVES not set")
	}
	n := 0
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(p) != ".sav" {
			return nil
		}
		orig, _ := os.ReadFile(p)
		on, err := NGPlus(orig)
		if errors.Is(err, ErrNoNGPlusFlag) {
			t.Logf("%s: unsupported layout", p)
			return nil
		}
		if err != nil {
			t.Errorf("%s: %v", p, err)
			return nil
		}
		b := bytes.Clone(orig)
		if err := SetNGPlus(b, !on); err != nil {
			t.Fatal(err)
		}
		if ok, _ := Verify(b); !ok {
			t.Errorf("%s: toggled save does not verify", p)
		}
		if got, _ := NGPlus(b); got == on {
			t.Errorf("%s: flag not toggled", p)
		}
		SetNGPlus(b, on)
		if !bytes.Equal(b, orig) {
			t.Errorf("%s: toggle back is not byte-identical", p)
		}
		n++
		return nil
	})
	t.Logf("round-tripped %d saves", n)
}
