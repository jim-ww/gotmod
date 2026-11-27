// Package mod applies and removes file-replacement mods in the game
// directory. A mod is a directory whose files mirror game paths.
//
// Apply backs up every original before touching anything and records
// hashes in a manifest; remove restores originals only for files that are
// still exactly what the mod installed, except settings files (*.ini),
// which belong to the user and the mod and go away with it. All writes are
// atomic.
package mod

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"gotmod/atomicfile"
)

const backupDir = "gotmod-backup"

type File struct {
	Path     string `json:"path"`     // relative to game dir, slash-separated
	OrigHash string `json:"orig_sha"` // empty if the file did not exist
	NewHash  string `json:"new_sha"`
}

type Manifest struct {
	Mod     string `json:"mod"`
	Applied bool   `json:"applied"`
	Files   []File `json:"files"`
}

func modRoot(gameDir, name string) string { return filepath.Join(gameDir, backupDir, name) }
func manifestPath(gameDir, name string) string {
	return filepath.Join(modRoot(gameDir, name), "manifest.json")
}
func backupPath(gameDir, name, rel string) string {
	return filepath.Join(modRoot(gameDir, name), "files", filepath.FromSlash(rel))
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// copyFile atomically copies src to dst and checks the copy's hash.
func copyFile(src, dst, wantHash string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	err = atomicfile.Write(dst, st.Mode().Perm(), func(w io.Writer) error {
		h := sha256.New()
		if _, err := io.Copy(io.MultiWriter(w, h), in); err != nil {
			return err
		}
		if got := hex.EncodeToString(h.Sum(nil)); wantHash != "" && got != wantHash {
			return fmt.Errorf("%s changed while copying", src)
		}
		return nil
	})
	return err
}

func readManifest(gameDir, name string) (*Manifest, error) {
	b, err := os.ReadFile(manifestPath(gameDir, name))
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

func writeManifest(gameDir string, m *Manifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(modRoot(gameDir, m.Mod), 0o755); err != nil {
		return err
	}
	return atomicfile.WriteFile(manifestPath(gameDir, m.Mod), b, 0o644)
}

// listModFiles returns slash-separated relative paths of all files in dir.
func listModFiles(dir string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s: not a regular file", p)
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	return out, err
}

// Apply installs the mod in modDir into gameDir.
func Apply(modDir, gameDir string) error {
	name := filepath.Base(filepath.Clean(modDir))
	if _, err := os.Stat(manifestPath(gameDir, name)); err == nil {
		return fmt.Errorf("mod %s is already applied (or half-applied); remove it first", name)
	}
	rels, err := listModFiles(modDir)
	if err != nil {
		return err
	}
	if len(rels) == 0 {
		return errors.New("mod has no files")
	}
	m := &Manifest{Mod: name}
	for _, rel := range rels {
		if strings.HasPrefix(rel, backupDir+"/") {
			return fmt.Errorf("%s: mods may not write into %s", rel, backupDir)
		}
		f := File{Path: rel}
		if f.NewHash, err = hashFile(filepath.Join(modDir, filepath.FromSlash(rel))); err != nil {
			return err
		}
		f.OrigHash, err = hashFile(filepath.Join(gameDir, filepath.FromSlash(rel)))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		m.Files = append(m.Files, f)
	}
	// 1. back up originals, then record the manifest
	for _, f := range m.Files {
		if f.OrigHash == "" {
			continue
		}
		if err := copyFile(filepath.Join(gameDir, filepath.FromSlash(f.Path)), backupPath(gameDir, name, f.Path), f.OrigHash); err != nil {
			return fmt.Errorf("backup %s: %w", f.Path, err)
		}
	}
	if err := writeManifest(gameDir, m); err != nil {
		return err
	}
	// 2. install mod files
	for _, f := range m.Files {
		dst := filepath.Join(gameDir, filepath.FromSlash(f.Path))
		if err := copyFile(filepath.Join(modDir, filepath.FromSlash(f.Path)), dst, f.NewHash); err != nil {
			return fmt.Errorf("install %s: %w (run remove to roll back)", f.Path, err)
		}
	}
	m.Applied = true
	return writeManifest(gameDir, m)
}

// Remove restores the originals of an applied (or half-applied) mod.
func Remove(name, gameDir string) error {
	m, err := readManifest(gameDir, name)
	if err != nil {
		return err
	}
	// check everything before changing anything
	for _, f := range m.Files {
		cur, err := hashFile(filepath.Join(gameDir, filepath.FromSlash(f.Path)))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if cur != f.NewHash && cur != f.OrigHash && !isSettings(f.Path) {
			return fmt.Errorf("%s was changed since the mod was applied, refusing", f.Path)
		}
		if f.OrigHash != "" {
			if h, err := hashFile(backupPath(gameDir, name, f.Path)); err != nil || h != f.OrigHash {
				return fmt.Errorf("backup of %s is missing or damaged", f.Path)
			}
		}
	}
	for _, f := range m.Files {
		dst := filepath.Join(gameDir, filepath.FromSlash(f.Path))
		cur, _ := hashFile(dst)
		switch {
		case cur == f.OrigHash:
		case f.OrigHash == "":
			if err := os.Remove(dst); err != nil {
				return err
			}
		default:
			if err := copyFile(backupPath(gameDir, name, f.Path), dst, f.OrigHash); err != nil {
				return fmt.Errorf("restore %s: %w", f.Path, err)
			}
		}
	}
	return os.RemoveAll(modRoot(gameDir, name))
}

// isSettings reports whether rel is a mod settings file, which users edit.
func isSettings(rel string) bool { return strings.EqualFold(filepath.Ext(rel), ".ini") }

// Applied lists mods with a manifest in gameDir.
func Applied(gameDir string) ([]Manifest, error) {
	ents, err := os.ReadDir(filepath.Join(gameDir, backupDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Manifest
	for _, e := range ents {
		if m, err := readManifest(gameDir, e.Name()); err == nil {
			out = append(out, *m)
		}
	}
	return out, nil
}
