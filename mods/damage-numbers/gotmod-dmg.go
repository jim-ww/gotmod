package main

import (
	"fmt"

	"gotmod"
)

// Damage numbers, research stage: find the player's HP with a value scan of
// the player entity tree (numpad, NumLock on).
//
//	Num1 start  Num2 decreased  Num3 unchanged  Num4 increased
//	Num5 list   Num6 watch writes to the first candidates for 10 s
//	Num7 watch writes to the player's HP for 10 s
//	Num8 log callers of setHealth (exe+69f790) for 10 s
//
// The player's HP is logged whenever it changes.

const (
	vkNum1 = 0x61 + iota
	vkNum2
	vkNum3
	vkNum4
	vkNum5
	vkNum6
	vkNum7
	vkNum8
)

// logHP logs the player's health (entity+0x1974) and max (+0x1970) when
// they change.
func logHP() {
	gen := gotmod.Generation()
	var last [2]float32
	for gotmod.Generation() == gen {
		gotmod.Sleep(50)
		p := player()
		if p == 0 {
			continue
		}
		now := [2]float32{gotmod.ReadF32(p + 0x1974), gotmod.ReadF32(p + 0x1970)}
		if now != last {
			gotmod.Log("dmg: hp %g / %g", now[0], now[1])
			last = now
		}
	}
}

func player() uint64 {
	cam := gotmod.ReadU64(gotmod.Addr("camGlobal"))
	if cam == 0 {
		return 0
	}
	if p := gotmod.ReadU64(cam + 0x820); p != 0 {
		return p
	}
	return gotmod.ReadU64(cam + 0x808)
}

func probe(line string) {
	gotmod.Log("dmg> %s", line)
	if err := gotmod.Probe(line); err != nil {
		gotmod.Log("dmg: %v", err)
	}
}

func main() {
	gotmod.OnKey(vkNum1, func() {
		p := player()
		if p == 0 {
			gotmod.Log("dmg: no player")
			return
		}
		probe(fmt.Sprintf("cand start %x 0x1000 3", p))
	})
	gotmod.OnKey(vkNum2, func() { probe("cand dec") })
	gotmod.OnKey(vkNum3, func() { probe("cand same") })
	gotmod.OnKey(vkNum4, func() { probe("cand inc") })
	gotmod.OnKey(vkNum5, func() { probe("cand list 40") })
	gotmod.OnKey(vkNum6, func() { probe("cand watch 10000") })
	gotmod.OnKey(vkNum7, func() {
		if p := player(); p != 0 {
			for range 6 {
				probe(fmt.Sprintf("watch %x", p+0x1974))
			}
		}
	})
	gotmod.OnKey(vkNum8, func() {
		for range 6 {
			probe("callers exe+69f790")
		}
	})
	go logHP()
}
