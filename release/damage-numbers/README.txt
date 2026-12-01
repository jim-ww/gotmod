gotmod damage numbers for Ghost of Tsushima DIRECTOR'S CUT (PC, Steam)
=======================================================================

Shows the damage each hit deals as a number rising above the enemy.
Kills are red. Quick hits on the same enemy add up.

INSTALL
1. Open the game folder: in Steam, right-click the game > Manage >
   Browse local files. It contains GhostOfTsushima.exe.
2. Copy these three files into it:
     version.dll  gotmod-dmg.dll  gotmod-dmg.ini
   With other gotmod mods, keep the newest version.dll and update the
   mods that came with an older one.
3. Linux / Steam Deck only: in Steam, right-click the game > Properties >
   Launch Options, and enter:
     WINEDLLOVERRIDES="version=n,b" %command%
4. Start the game.

SETTINGS
gotmod-dmg.ini in the game folder: size, how long numbers stay, how far
away hits still show, and whether to show the damage you take. Changes
apply within a second of saving.

UNINSTALL
Delete gotmod-dmg.dll and gotmod-dmg.ini, and version.dll unless another
gotmod mod uses it. Remove the launch option if you set it and no other
gotmod mod needs it. gotmod-hook.log can be deleted too.

PROBLEMS
- Nothing shows: check gotmod-hook.log in the game folder. On Linux,
  check the launch option.
- Hits by allies near you show numbers too.
- The mod finds the game code it changes by pattern, so most game updates
  don't break it. If one does, it leaves the game alone instead of
  crashing it, and gotmod-hook.log says which part was not found.
- Some antivirus programs flag unsigned DLLs that patch games.

License: GPL-3.0-only, see LICENSE. Source: https://github.com/jim-ww/gotmod
