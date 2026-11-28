# gotmod

Modding tools for **Ghost of Tsushima DIRECTOR'S CUT** (PC, Steam build): an in-game hook with a Go script runtime, a first-person mod built on it, and a CLI for file mods, archives and saves.

## Layout

| Path | What |
|---|---|
| `hook/` | `version.dll` proxy (Go c-shared + C). Loads into the game, finds the code it patches by byte pattern, and patches it with all other game threads suspended. Runs the `gotmod-*.go` scripts at game start and on F10. |
| `hook/native/` | Plugins (plain C), loaded from every `gotmod-*.dll` and reloaded on F10 when the file changed; API in `plugin.h`. First person is `gotmod-fp.dll` (`fpcam.c`): camera, body follow, head hiding. The hook owns the detours and forwards them to the plugins. |
| `mods/first-person/` | The first-person script (`gotmod-probe.go`) and settings (`gotmod-fp.ini`). |
| `mods/skip-intro/` | A file mod: replaces the splash video. |
| `sig/` | Byte patterns for the game addresses the hook uses (`sig.Game`), so it is not tied to one game build. |
| `mod/` | File mod install/remove: atomic copies, backups and a hash manifest in `<game>/gotmod-backup/`. |
| `save/`, `save.go` | Save parsing and checksums, NG+ flag. |
| `psarc.go`, `dsar.go` | Game archive reading (no repacking yet). |
| `cmd/xref` | Static disassembler for the exe: string refs, call targets, function dumps. |
| `cmd/sigmake` | Builds unique patterns for addresses in the exe. |
| `cmd/recdiff` | Diffs first-person debug recordings. |
| `docs/research.md` | Notes on formats and game internals. |

C is used where Go can't run: code that game threads call every frame (detours and their assembly stubs), the `version.dll` export forwarding, and thread suspension during patching.

## Build

Linux with Nix (mingw cross compiler, fully static DLLs):

```
hook/build.sh                                   # -> build/version.dll, build/gotmod-fp.dll
go run . hook-install build/version.dll <game>  # installs both DLLs
go run . mod-apply mods/first-person <game>
```

Under Proton, the game needs the launch option `WINEDLLOVERRIDES="version=n,b" %command%`. The hook logs to `<game>/gotmod-hook.log`.

Plugin and script changes apply on F10 without a restart; `version.dll` changes need one.

## CLI

```
gotmod hook-install <version.dll> <game> | hook-uninstall <game>   # with the gotmod-*.dll plugins next to it
gotmod mod-apply <moddir> <game> | mod-remove <name> <game> | mod-list <game>
gotmod info <archive>... | list <archive> | extract <archive> <outdir> [filter]
gotmod sig-check <game>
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
| `Addr(name)` | address of a `sig.Game` entry, 0 if not found |
| `Read(addr, n)`, `ReadU64`, `ReadF32` | read game memory (`nil`/0 if unmapped) |
| `Write(addr, bytes)` | write game memory |
| `Eval(expr)` | `exe+1edbe48`, `@camGlobal`, `[ptr]+10`-style address expressions |
| `Probe(line)` | run a probe command (see `hook/probe_windows.go`) |
| `Sleep(ms)` | |
| `Generation()` | changes on every F10; long-running goroutines must exit when it does |
| `FirstPerson*` | first-person plugin controls |

## Game updates

The hook finds every address by a byte pattern that must match exactly once, wildcarding branch targets and rip-relative offsets, so it keeps working when an update only moves code. If a function itself changed, its pattern no longer matches and the features using it stay off (see `gotmod-hook.log`). To fix:

```
go run . sig-check <game>                          # which patterns fail
go run ./cmd/sigmake -exe <old exe> name=<rva> ... # or find the function in the new exe
```

and update `sig/game.go` (plugin hooks: `hooks` in `hook/native/fpcam.c`). Struct offsets used by the plugin and `gotmod-fp.ini` are not covered.

## Debugging

- `GOTMOD_DEV=1` in the game's environment enables the camera finder (F7, F8, F9) and `gotmod-probe.txt` line probes on F10 when there are no `gotmod-*.go` scripts.
- `debug = 1` in `gotmod-fp.ini` enables the first-person recorder (F11 writes `gotmod-rec-N.bin` for `cmd/recdiff`), End to toggle body follow, and extra log lines.

## Support the project

**Monero (XMR)**

`83YGRqP8uHed6NeegZQeX9ccCxbzoRHHEEi7pTwk4aqdJZEVXXA6NWtetnsEM2v33zFBBt3Rp6DNhU9qhJEGPspU14yN8t7`

## License

GPL-3.0-only. Free to use, study, share, and modify — provided you keep the same freedoms for others.
