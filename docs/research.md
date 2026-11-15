# Research notes

## Game files

- `cache_pc/psarc/*.psarc`: 55 archives, ~52 GB.
  - `music_*`: plain PSARC v1.4, zlib, 64 KiB blocks.
  - all others: PSARC wrapped in DSAR (LE header, 32-byte chunk table; codec 0 = stored, 3 = LZ4 block, 254 = padding).
  - files are bucketed into archives by first letter of name (`gapack_misc_n` -> `norio.xpps`).
- Inner formats:
  - `.wem` (90k): Wwise RIFF audio, standard tools work.
  - `bitmaps/*.sps` (27k): `XTBS` header + compressed payload (unknown codec, LZSS-like flag bytes).
  - `meshes/*.xmesh` (2.4k): `SMBS`, same compression.
  - `.xpps` / `.sprig.xpps` (3.6k): `KCAP` packs (levels, characters, cinematics, embedded audio). Gameplay tuning likely lives here. Undocumented.
- `movies/**/*.webm`: plain video.
- exe builds archive names from `%s.psarc`; whether it accepts extra/override archives is unverified.

## Saves

Location: `Documents/Ghost of Tsushima DIRECTOR'S CUT/<steamid>/{manual_NNNN,auto,backup_NN}.sav`.

Header (LE):

| off | value | meaning |
|---|---|---|
| 0x00 | 334 | format version (same in 2024 and 2025 saves) |
| 0x04 | u32 | file size |
| 0x08 | u32 | checksum: `version + filesize + sum(bytes[12:])` (u32 wrap). Verified on 1621 saves. No key or signature. |
| 0x0c | 49 | count of u64 hashes that follow (0x10..0x198) |

Body: packed, unaligned, mostly plaintext.
- hashed keys: sorted `u32 hash, u32 kind` tables; kind 1 is followed by a type tag `u64 typehash, u32 len, name` (`float`, `int`) and the value.
- length-prefixed strings (`u32 len, bytes`), e.g. equipment slots: `AssassinTanto`, `WeaponSword` -> `SwordKatana`, `WeaponBow` -> `Mediumbow`, `Nil` = empty.
- item/cosmetic unlock lists by name (`HalfMask*`, `Helm*`, `*NGPlus01`...), skill names (`StoneStance`, `HeavyKunai`...), collectible counters (`HealthPiece`, `SamuraiPoint`...).
- high-entropy block near the end, probably the thumbnail.
- hash function: unknown (not FNV/CRC/MD5 of the plain name).
- `0xBADBAD13 ^ x` u32 sync markers (writer `0x14080cdf0`).
- NG+ flag: byte right before the first double marker `13addbba13addbba`. 1 in every save of the real NG+ run (0424+), 0 in all first-playthrough and Cheat Engine saves. The very first prologue save (`manual_0000` 2024) has no such anchor.
- record count at 0x198 (0x430-byte records): 1 fresh, 2 NG+ and Cheat Engine, 4 late game.

Exe (GhostOfTsushima.exe, unpacked PE32+):
- save writer `0x14052a2f0` (starts at file offset 0x0c, ends with DEADFEED), loader around `0x140522700`.
- writer primitives: `e210` u8, `e770` u32, `e7c0`/`e300` u64, `e230` f32, `e0a0` raw bytes, `e840` length-prefixed string, `ea80` u32 or u8 by stream flag.
- archetype string hash `0x1404e1000`: lowercase, `h = h*101 + c`, "nil" -> -1.
- script descriptors store name + precomputed u64 hash (e.g. `NEW_GAME_PLUS_ACTIVE` = 0x5af31c9564ece40d); `gotmod`'s `cmd/xref -pairs` extracts them.

Reference saves (2024 "final boss fight" zip):
- `manual_0003`: early first playthrough.
- `manual_0421`..`0423`: end of first playthrough.
- `manual_0424`: first save of real game-made NG+ (sword slot `Nil`, world reset).

## What each mod needs

### 1. NG+ benefits with zero map progress
- Full save parser that round-trips byte-identical.
- Diff end-of-game (0423) -> NG+ start (0424), and NG+ start vs early normal save (0003): isolates NG+ flags vs carried-over state vs world reset.
- Re-sign edited saves with `save.Fix`. Still confirm in game that a re-signed edit loads.
- Then either patch flags into a fresh save, or reset world state in an NG+ save.

### 2. Gear levels (tanto, katana, bow...)
- (a) set the level: save edit. Need a pair of saves right before/after a single upgrade at a smith to locate the field.
- (b) change what a level does (damage, stealth kill stats): game data in `KCAP` packs + archive rebuild. Much harder.

### 3. Inventory/save editor
- Same parser + writer, plus a growing map of known fields (names come from diffs, or from the hash function once found).

### Safety
- Never write in place: temp file in the same dir, fsync, rename, fsync dir.
- Back up originals before the first change; verify output by re-parsing before the rename.
- Refuse to touch saves/archives while the game is running.
