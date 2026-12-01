package sig

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolve(t *testing.T) {
	// mov rax,[rip+0x10]; ret; ... call rel32 -0x10
	d := []byte{0x90, 0x48, 0x8b, 0x05, 0x10, 0x00, 0x00, 0x00, 0xc3, 0xe8, 0xf0, 0xff, 0xff, 0xff, 0xcc}
	c := Code{Data: d, RVA: 0x1000}
	for _, tc := range []struct {
		s    Sig
		want uint64
	}{
		{Sig{Name: "data", Pat: "48 8b 05 ?? ?? ?? ?? c3", Off: 3, Rel: true, End: 7}, 0x1001 + 7 + 0x10},
		{Sig{Name: "ret", Pat: "e8 ?? ?? ?? ?? cc", Off: 5}, 0x1009 + 5},
		{Sig{Name: "call", Pat: "e8 ?? ?? ?? ?? cc", Off: 1, Rel: true, End: 5}, 0x1009 + 5 - 0x10},
	} {
		got, err := c.Resolve(tc.s)
		if err != nil || got != tc.want {
			t.Errorf("%s: got %x, %v; want %x", tc.s.Name, got, err, tc.want)
		}
	}
	if _, err := c.Resolve(Sig{Name: "dup", Pat: "?? ff"}); err == nil {
		t.Error("expected error for a pattern without a unique match")
	}
	if _, err := c.Resolve(Sig{Name: "none", Pat: "11 22"}); err == nil {
		t.Error("expected error for a missing pattern")
	}
}

func TestCompile(t *testing.T) {
	for _, bad := range []string{"?? ??", "zz", "123"} {
		if _, err := Compile(bad); err == nil {
			t.Errorf("Compile(%q) succeeded", bad)
		}
	}
}

// TestGame checks the patterns of the built plugins against the installed
// game, if there are both.
func TestGame(t *testing.T) {
	c, err := FromFile("../../GhostOfTsushima.exe")
	if err != nil {
		t.Skip(err)
	}
	dlls, _ := filepath.Glob("../build/gotmod-*.dll")
	if len(dlls) == 0 {
		t.Skip("no plugins in ../build")
	}
	for _, dll := range dlls {
		b, err := os.ReadFile(dll)
		if err != nil {
			t.Fatal(err)
		}
		pats := PatternsIn(b)
		if len(pats) == 0 {
			t.Errorf("%s: no patterns", dll)
		}
		for _, p := range pats {
			if _, err := c.Resolve(Sig{Name: p, Pat: p}); err != nil {
				t.Errorf("%s: %v", dll, err)
			}
		}
	}
}
