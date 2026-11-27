package mod

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		return "<missing>"
	}
	return string(b)
}

func TestApplyRemove(t *testing.T) {
	game, mods := t.TempDir(), t.TempDir()
	write(t, filepath.Join(game, "movies/a.webm"), "orig")
	md := filepath.Join(mods, "m")
	write(t, filepath.Join(md, "movies/a.webm"), "new")
	write(t, filepath.Join(md, "extra.txt"), "added")

	if err := Apply(md, game); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(game, "movies/a.webm")); got != "new" {
		t.Fatalf("after apply: %q", got)
	}
	if err := Apply(md, game); err == nil {
		t.Fatal("second apply succeeded")
	}
	if err := Remove("m", game); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(game, "movies/a.webm")); got != "orig" {
		t.Fatalf("after remove: %q", got)
	}
	if got := read(t, filepath.Join(game, "extra.txt")); got != "<missing>" {
		t.Fatalf("added file not removed: %q", got)
	}
	if _, err := os.Stat(filepath.Join(game, backupDir, "m")); !os.IsNotExist(err) {
		t.Fatal("backup dir left behind")
	}
}

func TestRemoveRefusesChangedFile(t *testing.T) {
	game, mods := t.TempDir(), t.TempDir()
	write(t, filepath.Join(game, "a"), "orig")
	md := filepath.Join(mods, "m")
	write(t, filepath.Join(md, "a"), "new")
	if err := Apply(md, game); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(game, "a"), "game update")
	if err := Remove("m", game); err == nil {
		t.Fatal("remove overwrote a changed file")
	}
	if got := read(t, filepath.Join(game, "a")); got != "game update" {
		t.Fatalf("file touched: %q", got)
	}
}

func TestRemoveAfterInterruptedApply(t *testing.T) {
	game, mods := t.TempDir(), t.TempDir()
	write(t, filepath.Join(game, "a"), "orig")
	write(t, filepath.Join(game, "b"), "orig-b")
	md := filepath.Join(mods, "m")
	write(t, filepath.Join(md, "a"), "new")
	write(t, filepath.Join(md, "b"), "new-b")
	if err := Apply(md, game); err != nil {
		t.Fatal(err)
	}
	// simulate a crash after installing only "a": put "b" back to original
	write(t, filepath.Join(game, "b"), "orig-b")
	if err := Remove("m", game); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(game, "a")) != "orig" || read(t, filepath.Join(game, "b")) != "orig-b" {
		t.Fatal("not restored")
	}
}

func TestRemoveEditedSettings(t *testing.T) {
	game, mods := t.TempDir(), t.TempDir()
	md := filepath.Join(mods, "m")
	write(t, filepath.Join(md, "m.ini"), "fov = 90")
	if err := Apply(md, game); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(game, "m.ini"), "fov = 120")
	if err := Remove("m", game); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(game, "m.ini")); got != "<missing>" {
		t.Fatalf("settings left behind: %q", got)
	}
}
