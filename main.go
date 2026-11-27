package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gotmod/mod"
	"gotmod/sig"
)

// sigCheck reports which of the hook's game addresses the exe has.
func sigCheck(path string) error {
	if fi, err := os.Stat(path); err == nil && fi.IsDir() {
		path = filepath.Join(path, "GhostOfTsushima.exe")
	}
	code, err := sig.FromFile(path)
	if err != nil {
		return err
	}
	bad := 0
	for _, s := range sig.Game {
		rva, err := code.Resolve(s)
		if err != nil {
			fmt.Println(err)
			bad++
			continue
		}
		fmt.Printf("%-14s exe+%x\n", s.Name, rva)
	}
	if bad > 0 {
		return fmt.Errorf("%d of %d addresses not found: regenerate them with cmd/sigmake", bad, len(sig.Game))
	}
	return nil
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage:
  gotmod info <archive>...
  gotmod list <archive>
  gotmod extract <archive> <outdir> [substring]
  gotmod save-info <file.sav>...
  gotmod save-ngplus <in.sav> <out.sav> on|off
  gotmod hook-install <version.dll> <gamedir>
  gotmod hook-uninstall <gamedir>
  gotmod mod-apply <moddir> <gamedir>
  gotmod mod-remove <name> <gamedir>
  gotmod mod-list <gamedir>
  gotmod sig-check <gamedir>|<exe>`)
	os.Exit(2)
}

func main() {
	if len(os.Args) < 3 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "info":
		for _, p := range os.Args[2:] {
			if err = info(p); err != nil {
				fmt.Fprintf(os.Stderr, "%s: %v\n", p, err)
			}
		}
		err = nil
	case "save-info":
		for _, p := range os.Args[2:] {
			if err = saveInfo(p); err != nil {
				break
			}
		}
	case "save-ngplus":
		if len(os.Args) != 5 || (os.Args[4] != "on" && os.Args[4] != "off") {
			usage()
		}
		err = saveNGPlus(os.Args[2], os.Args[3], os.Args[4] == "on")
	case "mod-apply":
		if len(os.Args) != 4 {
			usage()
		}
		if err = mod.Apply(os.Args[2], os.Args[3]); err == nil {
			fmt.Println("applied", os.Args[2])
		}
	case "mod-remove":
		if len(os.Args) != 4 {
			usage()
		}
		if err = mod.Remove(os.Args[2], os.Args[3]); err == nil {
			fmt.Println("removed", os.Args[2])
		}
	case "mod-list":
		var ms []mod.Manifest
		if ms, err = mod.Applied(os.Args[2]); err == nil {
			for _, m := range ms {
				fmt.Printf("%s applied=%v files=%d\n", m.Mod, m.Applied, len(m.Files))
			}
		}
	case "hook-install":
		if len(os.Args) != 4 {
			usage()
		}
		err = hookInstall(os.Args[2], os.Args[3])
	case "hook-uninstall":
		err = hookUninstall(os.Args[2])
	case "sig-check":
		err = sigCheck(os.Args[2])
	case "list":
		err = list(os.Args[2])
	case "extract":
		if len(os.Args) < 4 {
			usage()
		}
		filter := ""
		if len(os.Args) > 4 {
			filter = os.Args[4]
		}
		err = extract(os.Args[2], os.Args[3], filter)
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func open(path string) (*archive, *psarc, error) {
	a, err := openArchive(path)
	if err != nil {
		return nil, nil, err
	}
	p, err := readPSARC(a)
	if err != nil {
		a.Close()
		return nil, nil, err
	}
	return a, p, nil
}

func info(path string) error {
	a, p, err := open(path)
	if err != nil {
		return err
	}
	defer a.Close()
	wrap := "raw"
	if a.chunks != nil {
		wrap = fmt.Sprintf("dsar(%d chunks)", len(a.chunks))
	}
	fmt.Printf("%s: %s psarc comp=%s block=%d flags=%#x entries=%d size=%d\n",
		filepath.Base(path), wrap, p.Comp, p.BlockSize, p.Flags, len(p.Entries), a.size)
	return nil
}

func list(path string) error {
	a, p, err := open(path)
	if err != nil {
		return err
	}
	defer a.Close()
	for _, e := range p.Entries[1:] {
		fmt.Printf("%12d  %s\n", e.USize, e.Name)
	}
	return nil
}

func extract(path, out, filter string) error {
	a, p, err := open(path)
	if err != nil {
		return err
	}
	defer a.Close()
	for i, e := range p.Entries {
		if i == 0 || !strings.Contains(e.Name, filter) {
			continue
		}
		name := filepath.Clean("/" + e.Name) // keep paths inside out
		dst := filepath.Join(out, name)
		data, err := p.Read(i)
		if err != nil {
			return fmt.Errorf("%s: %w", e.Name, err)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			return err
		}
		fmt.Println(dst)
	}
	return nil
}
