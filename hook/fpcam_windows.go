package main

/*
void fp_init(unsigned long long cam_global_addr, unsigned long long update_world_addr);
void fp_enable(int on);
void fp_config(int boff, int idx, float fwd, float up);
void *fp_entry(void);
*/
import "C"

import (
	"encoding/binary"
	"fmt"
)

const (
	rvaSetTransform = 0x7ec160
	rvaUpdateWorld  = 0x7ed500
	rvaCamGlobal    = 0x1edbe48
)

// original first 12 bytes of SetTransform; the detour refuses to install
// on any other game build
var setTransformOrig = []byte{0x0f, 0x10, 0x02, 0x0f, 0x11, 0x81, 0x00, 0x01, 0x00, 0x00, 0x0f, 0x10}

// firstPerson installs (on) or removes the SetTransform detour.
func firstPerson(on bool) error {
	base := uint64(exeBase())
	target := base + rvaSetTransform
	if !on {
		C.fp_enable(0)
		if _, ok := originals[target]; !ok {
			return nil
		}
		return writeCode(target, originals[target])
	}
	C.fp_init(C.ulonglong(base+rvaCamGlobal), C.ulonglong(base+rvaUpdateWorld))
	jmp := make([]byte, 12) // mov rax, imm64; jmp rax
	jmp[0], jmp[1] = 0x48, 0xb8
	binary.LittleEndian.PutUint64(jmp[2:], uint64(uintptr(C.fp_entry())))
	jmp[10], jmp[11] = 0xff, 0xe0
	if err := applyPatch(target, setTransformOrig, jmp); err != nil {
		return fmt.Errorf("first person: %w", err)
	}
	C.fp_enable(1)
	return nil
}

func firstPersonConfig(bonesOff, boneIdx int, fwd, up float32) {
	C.fp_config(C.int(bonesOff), C.int(boneIdx), C.float(fwd), C.float(up))
}
