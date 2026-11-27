# gotmod

A mod tool for **Ghost of Tsushima DIRECTOR'S CUT** (PC). It installs and removes mods safely, edits saves, and loads a small hook that makes in-game mods like first person possible.

Included mods:

- **first-person**: play in first person, with adjustable FOV. The camera sits at Jin's eyes and his head is hidden, so you don't see inside it. His body follows where you look, and the game's own stealth-kill animations are left intact.
- **skip-intro**: skips the splash videos at startup.

Save tool:

- **NG+ flag**: marks any save as New Game+.

Everything gotmod writes (game files, saves, settings) is written safely. If the game or your PC crashes halfway, you are left with either the old file or the new one, never a broken one. Every file a mod replaces is backed up first.

## What you need

- The PC version of the game, Steam build. The hook checks the game's code and refuses to patch anything if your build differs.
- The gotmod release, unpacked into any folder. It looks like this:

  ```
  gotmod-release/
    gotmod.exe          the tool (just "gotmod" on Linux)
    version.dll         the hook
    gotmod-fp.dll       first-person code, used by the hook
    mods/
      first-person/     one folder per mod
      skip-intro/
  ```

gotmod has no window. You run it from a terminal:
- **Windows:** open the release folder in Explorer, click the address bar, type `cmd` and press Enter.
- **Linux:** open a terminal in the release folder.

You also need your **game folder**, the one that contains `GhostOfTsushima.exe`. In Steam, right-click the game, then Manage, then Browse local files, and copy the path from the file manager. For a default Steam install it is something like:

- Windows: `C:\Program Files (x86)\Steam\steamapps\common\Ghost of Tsushima DIRECTOR'S CUT`
- Linux: `$HOME/.local/share/Steam/steamapps/common/Ghost of Tsushima DIRECTOR'S CUT` (write `$HOME`, not `~`: `~` doesn't work inside quotes)

Every command below is `gotmod <what to do> <arguments>`. Where it says `<game>`, put your game folder path in double quotes. For example, on Windows:

```
gotmod mod-list "C:\Program Files (x86)\Steam\steamapps\common\Ghost of Tsushima DIRECTOR'S CUT"
```

On Linux, write `./gotmod` instead of `gotmod`.

## Install the hook

The first-person mod needs the hook. The skip-intro mod and the save tool don't.

```
gotmod hook-install version.dll "<game>"
```

This copies `version.dll` and `gotmod-fp.dll` into the game folder. The game loads `version.dll` by itself at startup. gotmod refuses to overwrite a `version.dll` that isn't its own, such as one from another mod.

**Linux / Steam Deck (Proton) only:** in Steam, set the game's launch options to

```
WINEDLLOVERRIDES="version=n,b" %command%
```

On Windows nothing else is needed.

To check that the hook works, start the game and look for `gotmod-hook.log` in the game folder.

## Install a mod

A mod is a folder inside `mods/`. Its files are copied into the game folder, at the same paths they have inside the mod folder. For example, `mods/skip-intro/movies/cutscene/splash_pc.webm` replaces `<game>/movies/cutscene/splash_pc.webm`. To install, give gotmod the mod's folder and your game folder:

```
gotmod mod-apply mods/first-person "<game>"
gotmod mod-apply mods/skip-intro "<game>"
```

Before copying, gotmod backs up every game file the mod replaces into `<game>/gotmod-backup/<mod name>/`, together with a list of what it installed. Don't delete that folder while the mod is installed: it's how removal gets your original files back.

See what is installed:

```
gotmod mod-list "<game>"
```

prints one line per installed mod, for example `first-person applied=true files=2`.

Remove a mod by its name (the folder name) and get the original files back:

```
gotmod mod-remove first-person "<game>"
```

If a mod's file has changed since you installed it, for example after a game update, gotmod refuses to remove the mod rather than throw that file away. Settings files (`.ini`) are the exception: they are yours to edit and are removed with the mod.

To update a mod to a newer release, remove it and apply the new one. This resets its settings, so copy your `.ini` somewhere first if you changed it, and copy your values back afterwards.

## First person

1. Install the hook and the `first-person` mod (see above).
2. Start the game. First person is on as soon as you're in control of Jin.

Keys:

| Key | Action |
|---|---|
| F6 | First person on / off (remembered across game starts) |
| PgUp / PgDn | Field of view +5 / -5 |
| Insert / Delete | Near clip +2 / -2 |
| Home | Calibrate the eye point: stand still, look straight ahead, press Home |
| F10 | Reload the mod and its settings |

Settings live in `gotmod-fp.ini` in the game folder, and each line explains what it does. The keys above save their changes there automatically. If you edit the file by hand, press F10 to apply your changes. The head-hiding and look-limit settings also apply on their own within a second of saving.

Things you can change there:
- **Body follow:** how far you can look sideways before Jin turns (`body_idle_max`), and how fast he turns.
- **Look limits:** how far you can look down and up. Optionally, how far you can look sideways while Jin doesn't turn, in stance or while striking (`yaw_max`). It's off by default because it drags the view along when Jin rolls.
- **Head hiding:** `hide_head = 0` shows Jin's head again.

The settings under "advanced" describe game internals. Change them only if a game update breaks something.

During cutscenes the game's camera takes over automatically.

## Remove the hook

```
gotmod hook-uninstall "<game>"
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

- **The game crashes or the mod does nothing.** Open `gotmod-hook.log` in the game folder. It records what the hook did. Include it when you report a problem. For more detail, set `debug = 1` in `gotmod-fp.ini`.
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

`mod-remove` restores only the files that still match what was installed, apart from `.ini` settings files. A mod can't write into `gotmod-backup`.

To look inside the game's archives:

```
gotmod info <game>/cache_pc/psarc/*.psarc
gotmod list <archive>
gotmod extract <archive> <outdir> [name filter]
```

Most data is packed inside archives. Only loose files, such as the movies, can be replaced so far. See `docs/research.md` for what is known about the formats.

### Script mods (Go, no rebuild)

The hook embeds a Go interpreter ([yaegi](https://github.com/traefik/yaegi)). At game start, and again on every F10, it runs `<game>/gotmod-probe.go`, a plain Go `package main` that imports `gotmod`. You can change the script and press F10 without restarting the game. See `mods/first-person/gotmod-probe.go` for a complete example.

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
| `Generation()` | changes on every F10; long-running loops should exit when it does |
| `FirstPerson*` | the native first-person camera: config, FOV, pitch limits, body follow |

Things to know:
- Goroutines from an earlier run keep going after F10. Stop them yourself: save `gotmod.Generation()` at start, and exit each loop when it changes.
- Write your own files atomically: write a temp file, then rename it.
- Only one script runs at a time.

### Native code

Code that runs every frame inside game functions is native. It comes in two parts:
- **The hook** (`version.dll`, `hook/`, Go + C) is a `version.dll` proxy. It owns the detours and patches the game's code with all other game threads suspended. Detours are only installed if the original bytes match the expected game build. Changes need a game restart.
- **The first-person plugin** (`gotmod-fp.dll`, `hook/native/fpcam.c`, plain C) holds the camera, body and head-hiding logic. The hook forwards its detours there, and installs any extra hooks the plugin lists in `fp_hooks` (see `hook/native/fp_hook.h`). On F10 the hook reloads the plugin if the file changed, so plugin changes need no restart.

Build on Linux with Nix:

```
hook/build.sh                                  # -> build/version.dll, build/gotmod-fp.dll
go run . hook-install build/version.dll <game>
```

Developer tools:
- Start the game with `GOTMOD_DEV=1` (for Proton: `GOTMOD_DEV=1 WINEDLLOVERRIDES="version=n,b" %command%`) to enable the hook's camera finder (F7, F8, F9) and `gotmod-probe.txt` line probes, which run on F10 when there is no `gotmod-probe.go`.
- `debug = 1` in `gotmod-fp.ini` enables the first-person recorder (F11 marks a moment and writes `gotmod-rec-N.bin`), End to toggle body follow, and extra log lines.
- `go run ./cmd/xref` is a small static disassembler for the exe: string refs, call targets, whole-function dumps.
- `go run ./cmd/recdiff` diffs the recordings.
