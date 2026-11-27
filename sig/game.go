package sig

// Game lists the Ghost of Tsushima DIRECTOR'S CUT addresses mods use.
// Regenerate a pattern with cmd/sigmake when a game update breaks it; the
// comments are the RVAs in build 1053.8.1212.1408.
var Game = []Sig{
	// SetTransform(entity, matrix)
	{Name: "setTransform", Pat: "0f 10 02 0f 11 81 00 01 00 00 0f 10 4a 10 0f 11 89 10 01 00 00"}, // 7ec160
	// UpdateWorld(entity), SetTransform's tail
	{Name: "updateWorld", Pat: "48 8b c4 53 48 81 ec 10 01 00 00 0f 29 70 e8 0f 29 78 d8 44 0f 29 40 c8 44 0f 29 48 b8 44 0f 29 50 a8 44 0f 29 58 98 48 8b 05 ?? ?? ?? ?? 48 33 c4 48 89 84 24 a0 00 00 00 48 8b 81 30 07 00 00"}, // 7ed500
	// pointer to the camera entity
	{Name: "camGlobal", Pat: "48 8b 1d ?? ?? ?? ?? 88 15 ?? ?? ?? ?? 48 85 db", Off: 3, Rel: true, End: 7}, // 1edbe48
	// SetTargetRotation(character, ...)
	{Name: "setTargetRot", Pat: "48 89 5c 24 08 57 48 83 ec 70 80 b9 48 01 00 00 01"}, // 93df50
	// SetFov(camera, degrees)
	{Name: "setFov", Pat: "40 53 48 83 ec 20 0f 2e 89 70 06 00 00 48 8b d9"}, // 7ec260
	// SetNearClip(camera, cm)
	{Name: "setNearClip", Pat: "40 53 48 83 ec 20 48 8b 01 48 8b d9 f3 0f 11 89 64 06 00 00"}, // 7ec360
	// writes a character's world-space bones
	{Name: "pose", Pat: "48 8b c4 53 41 54 48 81 ec b8 00 00 00 48 89 68 18"}, // b2e750
	// return address of the camera driver's SetTransform call
	{Name: "driverRet", Pat: "e8 ?? ?? ?? ?? f3 44 0f 5e 87 e0 05 00 00 41 0f 28 c0", Off: 5}, // 674381
}

// Lookup returns the sig with the given name.
func Lookup(name string) (Sig, bool) {
	for _, s := range Game {
		if s.Name == name {
			return s, true
		}
	}
	return Sig{}, false
}
