# gotmod

Modding tools for **Ghost of Tsushima DIRECTOR'S CUT** (PC, Steam build): an in-game runtime that loads C plugins and Go scripts, first-person and damage-number mods built on it, and a CLI for file mods, archives and saves.

## Layout

| Path | What |
|---|---|
| `hook/` | The runtime, `version.dll` (Go c-shared + C): loads every `gotmod-*.dll` plugin, finds the code each one hooks by byte pattern, patches it with all other game threads suspended, and forwards DXGI Present for drawing. Runs `gotmod-*.go` scripts at game start and on F10. Knows nothing about any mod. |
| `hook/native/` | Plugins (plain C), API in `plugin.h`. `fpcam.c` is first person (`gotmod-fp.dll`): camera, body follow, head hiding, its ini and keys. `dmg.c` is damage numbers (`gotmod-dmg.dll`), drawn with D3D12. `font.h` is a digit atlas from `cmd/fontbake`. |
| `mods/first-person/`, `mods/damage-numbers/` | The plugins' default settings (`gotmod-fp.ini`, `gotmod-dmg.ini`). |
| `mods/skip-intro/` | A file mod: replaces the splash video. |
| `sig/` | Byte pattern matching, so mods are not tied to one game build. |
| `mod/` | File mod install/remove: atomic copies, backups and a hash manifest in `<game>/gotmod-backup/`. |
| `save/`, `save.go` | Save parsing and checksums, NG+ flag. |
| `psarc.go`, `dsar.go` | Game archive reading (no repacking yet). |
| `cmd/xref` | Static disassembler for the exe: string refs, call targets, function dumps. |
| `cmd/sigmake` | Builds unique patterns for addresses in the exe. |
| `cmd/recdiff` | Diffs first-person debug recordings (the recorder is gone with the first-person script). |
| `cmd/fontbake` | Renders the digit atlas `hook/native/font.h`. |
| `release/` | READMEs of the release zips (`make` builds them into `dist/`). |
| `docs/research.md` | Notes on formats and game internals. |

C is used where Go can't run: code that game threads call (plugins), the `version.dll` export forwarding, and thread suspension during patching.

### Plugins

A plugin lists its hooks in `gm_hooks` (`hook/native/plugin.h`): a name, a pattern, the kind (detour, call, or address only), the replacement function and where to store the original and the found address. Entries marked `GM_REQUIRED` keep all of the plugin's hooks off when one is missing. Each hooked site jumps through a small cell to the live plugin copy, with registers and stack untouched, so hooked functions may have any signature. On F10 a changed plugin file is loaded again and takes over its hooks; old copies stay loaded. Plugins export `gm_api = GM_API` and the host skips plugins built for another API version.

## Build

Linux with Nix (mingw cross compiler, fully static DLLs):

```
hook/build.sh                                   # -> build/version.dll, build/gotmod-fp.dll, build/gotmod-dmg.dll
go run . hook-install build/version.dll <game>  # installs it with the plugins
go run . mod-apply mods/first-person <game>     # settings
make                                            # release zips in dist/
```

Under Proton, the game needs the launch option `WINEDLLOVERRIDES="version=n,b" %command%`. The hook logs to `<game>/gotmod-hook.log`.

Plugin and script changes apply on F10 without a restart, ini changes within a second; `version.dll` changes need a restart.

## CLI

```
gotmod hook-install <version.dll> <game> | hook-uninstall <game>   # with the gotmod-*.dll plugins next to it
gotmod mod-apply <moddir> <game> | mod-remove <name> <game> | mod-list <game>
gotmod info <archive>... | list <archive> | extract <archive> <outdir> [filter]
gotmod sig-check <game> [plugindir]   # the plugins' patterns against the exe
gotmod save-info <file.sav>... | save-ngplus <in.sav> <out.sav> on|off
```

`mod-remove` restores only files that still match what was installed, except `.ini` settings files. All writes are atomic.

## Scripts

Every `<game>/gotmod-*.go` is a Go `package main` run by [yaegi](https://github.com/traefik/yaegi) in its own interpreter; it imports `gotmod`:

| Function | What it does |
|---|---|
| `Log(format, args...)` | write to `gotmod-hook.log` |
| `OnKey(vk, fn)` | run `fn` on key press (several scripts may share a key); cleared on every F10 |
| `ExeBase()`, `GameDir()` | exe load address, game folder |
| `Addr(name)` | address a plugin found under that `gm_hook` name, 0 if none |
| `Read(addr, n)`, `ReadU64`, `ReadF32` | read game memory (`nil`/0 if unmapped) |
| `Write(addr, bytes)` | write game memory |
| `Eval(expr)` | `exe+1edbe48`, `@camGlobal`, `[ptr]+10`-style address expressions |
| `Probe(line)` | run a probe command (see `hook/probe_windows.go`) |
| `Sleep(ms)` | |
| `Generation()` | changes on every F10; long-running goroutines must exit when it does |

## Game updates

The runtime finds every address a plugin lists by a byte pattern that must match exactly once, wildcarding branch targets and rip-relative offsets, so it keeps working when an update only moves code. If a function itself changed, its pattern no longer matches and the features using it stay off (see `gotmod-hook.log`). To fix:

```
go run . sig-check <game> build                    # which patterns fail
go run ./cmd/sigmake -exe <old exe> name=<rva> ... # or find the function in the new exe
```

and update the `hooks` table in the plugin (`hook/native/fpcam.c`, `dmg.c`). Struct offsets used by the plugins and `gotmod-fp.ini` are not covered.

## Debugging

- `GOTMOD_DEV=1` in the game's environment enables the camera finder (F7, F8, F9) and `gotmod-probe.txt` line probes on F10 when there are no `gotmod-*.go` scripts.
- `debug = 1` in `gotmod-fp.ini` enables End to toggle body follow, and extra log lines.

## Support the project

**Monero (XMR)**

`83YGRqP8uHed6NeegZQeX9ccCxbzoRHHEEi7pTwk4aqdJZEVXXA6NWtetnsEM2v33zFBBt3Rp6DNhU9qhJEGPspU14yN8t7`

## License

GPL-3.0-only. Free to use, study, share, and modify — provided you keep the same freedoms for others.
