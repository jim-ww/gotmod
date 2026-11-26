package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"gotmod/atomicfile"
)

// hookMarker is a string only our proxy DLL contains.
var hookMarker = []byte("gotmod-hook.log")

const (
	hookName   = "version.dll"
	pluginName = "gotmod-fp.dll"
)

func isOurHook(path string) (bool, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	return bytes.Contains(b, hookMarker), nil
}

func hookInstall(dll, gameDir string) error {
	b, err := os.ReadFile(dll)
	if err != nil {
		return err
	}
	if !bytes.Contains(b, hookMarker) {
		return fmt.Errorf("%s is not a gotmod hook build", dll)
	}
	dst := filepath.Join(gameDir, hookName)
	if _, err := os.Stat(dst); err == nil {
		ours, err := isOurHook(dst)
		if err != nil {
			return err
		}
		if !ours {
			return fmt.Errorf("%s exists and is not ours, refusing to overwrite", dst)
		}
	}
	// the first-person plugin goes first: a running game picks it up on
	// F10, a new version.dll only on restart
	plugin := filepath.Join(filepath.Dir(dll), pluginName)
	if pb, err := os.ReadFile(plugin); err == nil {
		pdst := filepath.Join(gameDir, pluginName)
		if err := atomicfile.WriteFile(pdst, pb, 0o644); err != nil {
			return err
		}
		fmt.Println("installed", pdst)
	}
	if err := atomicfile.WriteFile(dst, b, 0o644); err != nil {
		return err
	}
	fmt.Println("installed", dst)
	return nil
}

func hookUninstall(gameDir string) error {
	dst := filepath.Join(gameDir, hookName)
	ours, err := isOurHook(dst)
	if os.IsNotExist(err) {
		fmt.Println("not installed")
		return nil
	}
	if err != nil {
		return err
	}
	if !ours {
		return fmt.Errorf("%s is not ours, leaving it", dst)
	}
	if err := os.Remove(dst); err != nil {
		return err
	}
	fmt.Println("removed", dst)
	plugin := filepath.Join(gameDir, pluginName)
	if err := os.Remove(plugin); err == nil {
		fmt.Println("removed", plugin)
	} else if !os.IsNotExist(err) {
		return err
	}
	return nil
}
