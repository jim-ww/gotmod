gotmod first person for Ghost of Tsushima DIRECTOR'S CUT (PC, Steam)
=====================================================================

Play in first person. The camera sits at Jin's eyes, his head is hidden,
and his body turns where you look. Stealth kills and cutscenes use the
game's own animations and cameras.

INSTALL
1. Open the game folder: in Steam, right-click the game > Manage >
   Browse local files. It contains GhostOfTsushima.exe.
2. Copy these three files into it:
     version.dll  gotmod-fp.dll  gotmod-fp.ini
   Updating from an older version: also delete gotmod-probe.go there.
   With other gotmod mods, keep the newest version.dll and update the
   mods that came with an older one.
3. Linux / Steam Deck only: in Steam, right-click the game > Properties >
   Launch Options, and enter:
     WINEDLLOVERRIDES="version=n,b" %command%
4. Start the game. First person is on once you control Jin.

KEYS
  F6               first person on / off
  PgUp / PgDn      field of view +5 / -5
  Insert / Delete  near clip +2 / -2
  Home             calibrate the eye point (stand still, look ahead)
  F10              load a replaced gotmod-fp.dll without restarting

SETTINGS
gotmod-fp.ini in the game folder. Each line explains itself. Changes apply
within a second of saving. The keys above save their changes there, except
F6: the game always starts in first person unless "enabled = 0" is set.

UNINSTALL
Delete the three files from the game folder (keep version.dll if another
gotmod mod uses it), and the launch option if you set it. gotmod-hook.log can be deleted too.

PROBLEMS
- Nothing happens: check gotmod-hook.log in the game folder. On Linux,
  check the launch option.
- The mod finds the game code it changes by pattern, so most game updates
  don't break it. If one does, it leaves the game alone instead of
  crashing it, and gotmod-hook.log says which part was not found.
- Some antivirus programs flag unsigned DLLs that patch games.

License: GPL-3.0-only, see LICENSE. Source: https://github.com/jim-ww/gotmod
