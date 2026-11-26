# gotmod

A mod tool for **Ghost of Tsushima DIRECTOR'S CUT** (PC). It installs and removes mods safely, edits saves, and loads a small hook that makes in-game mods like first person possible.

Included mods:

- **first-person**: play in first person, with adjustable FOV. Jin's body follows where you look, and the game's own stealth-kill animations are left intact.
- **skip-intro**: skips the splash videos at startup.

Save tool:

- **NG+ flag**: marks any save as New Game+.

Everything gotmod writes (game files, saves, settings) is written safely. If the game or your PC crashes halfway, you are left with either the old file or the new one, never a broken one. Every file a mod replaces is backed up first.

## What you need

- The PC version of the game, Steam build. The hook checks the game's code and refuses to patch anything if your build differs.
- From the release: `gotmod` (`gotmod.exe` on Windows), `version.dll` and the `mods` folder.

In the commands below, `<game>` is your game folder, the one that contains `GhostOfTsushima.exe`. In Steam, right-click the game, then Manage, then Browse local files. If the path contains spaces, put it in quotes.

## Install the hook

The first-person mod needs the hook. The skip-intro mod and the save tool don't.

```
gotmod hook-install version.dll <game>
```

gotmod refuses to overwrite a `version.dll` that isn't its own, such as one from another mod.

**Linux / Steam Deck (Proton) only:** in Steam, set the game's launch options to

```
WINEDLLOVERRIDES="version=n,b" %command%
```

On Windows nothing else is needed.

To check that the hook works, start the game and look for `gotmod-hook.log` in the game folder.

## Install a mod

```
gotmod mod-apply mods/first-person <game>
gotmod mod-apply mods/skip-intro <game>
```

See what is installed:

```
gotmod mod-list <game>
```

Remove a mod and get the original files back:

```
gotmod mod-remove first-person <game>
```

If a mod's file has changed since you installed it, gotmod won't delete it, so it never throws away your edits. The first-person settings file changes whenever you adjust settings in game. If removal refuses because of it, delete `gotmod-fp.ini` from the game folder yourself and run the command again.

## First person

1. Install the hook and the `first-person` mod (see above).
2. Start the game and load your save.
3. Press **F10**. This turns first person on. Press F10 again after every game start.

Keys:

| Key | Action |
|---|---|
| F6 | First person on / off |
| PgUp / PgDn | Field of view +5 / -5 |
| Insert / Delete | Near clip +2 / -2 (higher hides more of your own head and body) |
| F10 | Reload the mod and its settings |

Settings live in `gotmod-fp.ini` in the game folder, and each line explains what it does. The keys above save their changes there automatically. If you edit the file by hand, press F10 to apply your changes.

During cutscenes the game's camera takes over automatically.

F7, F8, F9, F11 and End are developer tools. You don't need them.

## Remove the hook

```
gotmod hook-uninstall <game>
```

Then clear the Steam launch option if you set it.

## NG+ save

gotmod can mark a save as New Game+, so the game treats it as an NG+ run.

1. **Back up your save folder first:** `Documents/Ghost of Tsushima DIRECTOR'S CUT/<number>/`
2. Run:

   ```
   gotmod save-ngplus manual_0003.sav manual_0099.sav on
   ```

   This reads `manual_0003.sav` and writes a new file, `manual_0099.sav`. Choose a number no other save uses. Your original save isn't touched.
3. Load the new save in game.

`off` removes the flag. `gotmod save-info <file.sav>` shows whether a save is NG+ and whether its checksum is valid.

## If something goes wrong

- **The game crashes or the mod does nothing.** Open `gotmod-hook.log` in the game folder. It records what the hook did. Include it when you report a problem.
- **The hook doesn't load on Linux.** Check the launch option above.
- **To get back to vanilla:** run `mod-remove` for each mod and then `hook-uninstall`. Use Steam's "Verify integrity of game files" only as a last resort.

---

## For mod developers

There are two kinds of mod.

### File mods

A file mod is a folder whose files mirror paths inside the game folder. For example, `mods/skip-intro/movies/cutscene/splash_pc.webm` replaces `<game>/movies/cutscene/splash_pc.webm`.

`mod-apply` does the following:
- copies the files in atomically;
- backs up each original to `<game>/gotmod-backup/<mod>/`;
- records SHA-256 hashes in a manifest.

`mod-remove` restores only the files that still match what was installed. A mod can't write into `gotmod-backup`.

To look inside the game's archives:

```
gotmod info <game>/cache_pc/psarc/*.psarc
gotmod list <archive>
gotmod extract <archive> <outdir> [name filter]
```

Most data is packed inside archives. Only loose files, such as the movies, can be replaced so far. See `docs/research.md` for what is known about the formats.

### Script mods (Go, no rebuild)

The hook embeds a Go interpreter ([yaegi](https://github.com/traefik/yaegi)). On F10 it runs `<game>/gotmod-probe.go`, a plain Go `package main` that imports `gotmod`. You can change the script and press F10 again without restarting the game. See `mods/first-person/gotmod-probe.go` for a complete example.

```go
package main

import "gotmod"

func main() {
	gotmod.Log("hello from %s", gotmod.GameDir())
	gotmod.OnKey(0x75, func() { gotmod.Log("F6 pressed") }) // virtual-key code
}
```

The `gotmod` package:

| Function | What it does |
|---|---|
| `Log(format, args...)` | write to `gotmod-hook.log` |
| `OnKey(vk, fn)` | run `fn` on key press; handlers are cleared on every F10 |
| `ExeBase()` | load address of the game exe |
| `Read(addr, n)`, `ReadU64(addr)`, `ReadF32(addr)` | read game memory (`nil`/0 if unmapped) |
| `Write(addr, bytes)` | write game memory (returns false on failure) |
| `Eval(expr)` | evaluate `exe+1edbe48`, `[ptr]+10`-style address expressions |
| `Probe(line)` | run a probe command (`dump`, `watch`, `callers`, …; see `hook/probe_windows.go`) |
| `Sleep(ms)`, `GameDir()` | |
| `FirstPerson*` | the native first-person camera: config, FOV, pitch limits, body follow |

Things to know:
- Goroutines from an earlier F10 keep running. Stop them yourself: the first-person script stores a generation id in an environment variable, and each loop exits when the value changes.
- Write your own files atomically: write a temp file, then rename it.
- Only one script runs at a time.

### Native code

Anything that runs every frame inside game functions, such as camera and rotation detours, lives in the hook DLL (`hook/`, Go + C). Native changes need a rebuild and a game restart. Build on Linux with Nix:

```
hook/build.sh                                  # -> build/version.dll
go run . hook-install build/version.dll <game>
```

The DLL is a `version.dll` proxy. Code patches are made with all other game threads suspended. Detours are only installed if the original bytes match the expected game build.

Other tools:
- `go run ./cmd/xref` is a small static disassembler for the exe: string refs, call targets, whole-function dumps.
- `go run ./cmd/recdiff` diffs the first-person debug recordings (F11 in the first-person script).
