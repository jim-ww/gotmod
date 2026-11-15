package main

/*
void fp_init(unsigned long long cam_global_addr, unsigned long long update_world_addr);
void fp_enable(int on);
void fp_config(int boff, int idx, float fwd, float up);
void *fp_entry(void);
int fp_body_init(unsigned long long target, const unsigned char *prologue, int n);
void fp_body_enable(int on);
void fp_body_config(float idle_deg, float move_deg);
void *fp_body_entry(void);
*/
import "C"

import (
	"encoding/binary"
	"fmt"
	"unsafe"
)

const (
	rvaSetTransform = 0x7ec160
	rvaUpdateWorld  = 0x7ed500
	rvaCamGlobal    = 0x1edbe48
	rvaSetTargetRot = 0x93df50
)

// prologue of SetTargetRotation: mov [rsp+8],rbx; push rdi; sub rsp,70h;
// cmp byte [rcx+148h],1 (17 bytes, no rip-relative operands)
var setTargetRotOrig = []byte{0x48, 0x89, 0x5c, 0x24, 0x08, 0x57, 0x48, 0x83, 0xec, 0x70, 0x80, 0xb9, 0x48, 0x01, 0x00, 0x00, 0x01}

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

// absJump returns "jmp [rip+0]; dq addr" padded with nops to n bytes.
func absJump(addr uint64, n int) []byte {
	b := make([]byte, n)
	copy(b, []byte{0xff, 0x25, 0, 0, 0, 0})
	binary.LittleEndian.PutUint64(b[6:], addr)
	for i := 14; i < n; i++ {
		b[i] = 0x90
	}
	return b
}

// firstPersonBody makes Jin's body yaw follow the camera (needs first
// person on). idleDeg/moveDeg: max camera-body yaw difference.
func firstPersonBody(on bool, idleDeg, moveDeg float32) error {
	target := uint64(exeBase()) + rvaSetTargetRot
	C.fp_body_config(C.float(idleDeg), C.float(moveDeg))
	if !on {
		C.fp_body_enable(0)
		if orig, ok := originals[target]; ok {
			return writeCode(target, orig)
		}
		return nil
	}
	p := setTargetRotOrig
	if C.fp_body_init(C.ulonglong(target), (*C.uchar)(unsafe.Pointer(&p[0])), C.int(len(p))) != 0 {
		return fmt.Errorf("body: cannot allocate trampoline")
	}
	if err := applyPatch(target, setTargetRotOrig, absJump(uint64(uintptr(C.fp_body_entry())), len(setTargetRotOrig))); err != nil {
		return fmt.Errorf("body: %w", err)
	}
	C.fp_body_enable(1)
	return nil
}
