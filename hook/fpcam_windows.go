package main

/*
void fp_init(unsigned long long cam_global_addr, unsigned long long update_world_addr, unsigned long long drv_ret);
void fp_pitch_config(float down_deg, float up_deg, int angle_off, float sign);
void fp_chest_config(int idx, int axis, float down_side_deg, float side_ref_deg);
unsigned long long fp_driver(void);
void fp_enable(int on);
void fp_config(int boff, int idx, float fwd, float up);
void fp_eye_config(float x, float y, float z, float blend);
void fp_hide_config(int first, int last);
void fp_set_pose_trampoline(void *t);
void *fp_pose_entry(void);
void fp_pose_stats(long *calls, long *hits, long *model, long *attach);
void *fp_entry(void);
void *make_tramp(unsigned long long target, const unsigned char *prologue, int n);
void fp_set_trampolines(void *set_rot, void *set_fov, void *set_near);
void fp_view_config(float fov_deg, float clip);
void *fp_fov_entry(void);
void *fp_near_entry(void);
void fp_body_enable(int on);
void fp_body_config(float idle_deg, float move_deg, float speed_deg);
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
	rvaSetFov       = 0x7ec260
	rvaSetNearClip  = 0x7ec360
	rvaPose         = 0xb2e750 // writes a character's world-space bones
	rvaDriverRet    = 0x674381 // return address of the camera driver's SetTransform call
)

// SetFov prologue: push rbx; sub rsp,20h; ucomiss xmm1,[rcx+670h]; mov rbx,rcx
var setFovOrig = []byte{0x40, 0x53, 0x48, 0x83, 0xec, 0x20, 0x0f, 0x2e, 0x89, 0x70, 0x06, 0x00, 0x00, 0x48, 0x8b, 0xd9}

// SetNearClip prologue: push rbx; sub rsp,20h; mov rax,[rcx]; mov rbx,rcx; movss [rcx+664h],xmm1
var setNearOrig = []byte{0x40, 0x53, 0x48, 0x83, 0xec, 0x20, 0x48, 0x8b, 0x01, 0x48, 0x8b, 0xd9, 0xf3, 0x0f, 0x11, 0x89, 0x64, 0x06, 0x00, 0x00}

// detour is a function replaced by a jump to entry, with a trampoline so
// the replacement can call the original.
type detour struct {
	rva   uint64
	orig  []byte
	tramp unsafe.Pointer
}

// prepare builds the trampoline. The C side must know it before install,
// since game threads may enter the hook as soon as the jump is written.
func (d *detour) prepare() error {
	if d.tramp != nil {
		return nil
	}
	target := uint64(exeBase()) + d.rva
	d.tramp = C.make_tramp(C.ulonglong(target), (*C.uchar)(unsafe.Pointer(&d.orig[0])), C.int(len(d.orig)))
	if d.tramp == nil {
		return fmt.Errorf("detour %x: cannot allocate trampoline", d.rva)
	}
	return nil
}

func (d *detour) install(entry unsafe.Pointer) error {
	if d.tramp == nil {
		return fmt.Errorf("detour %x: not prepared", d.rva)
	}
	return applyPatch(uint64(exeBase())+d.rva, d.orig, absJump(uint64(uintptr(entry)), len(d.orig)))
}

func (d *detour) remove() error {
	target := uint64(exeBase()) + d.rva
	if orig, ok := originals[target]; ok {
		return writeCode(target, orig)
	}
	return nil
}

var (
	rotDetour  = &detour{rva: rvaSetTargetRot, orig: setTargetRotOrig}
	fovDetour  = &detour{rva: rvaSetFov, orig: setFovOrig}
	nearDetour = &detour{rva: rvaSetNearClip, orig: setNearOrig}
	poseDetour = &detour{rva: rvaPose, orig: poseOrig}
)

// prologue of the pose function: mov rax,rsp; push rbx; push r12;
// sub rsp,0b8h; mov [rax+18h],rbp (17 bytes, no rip-relative operands)
var poseOrig = []byte{0x48, 0x8b, 0xc4, 0x53, 0x41, 0x54, 0x48, 0x81, 0xec, 0xb8, 0x00, 0x00, 0x00, 0x48, 0x89, 0x68, 0x18}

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
		for _, d := range []*detour{fovDetour, nearDetour, poseDetour} {
			if err := d.remove(); err != nil {
				return err
			}
		}
		if _, ok := originals[target]; !ok {
			return nil
		}
		return writeCode(target, originals[target])
	}
	C.fp_init(C.ulonglong(base+rvaCamGlobal), C.ulonglong(base+rvaUpdateWorld), C.ulonglong(base+rvaDriverRet))
	jmp := make([]byte, 12) // mov rax, imm64; jmp rax
	jmp[0], jmp[1] = 0x48, 0xb8
	binary.LittleEndian.PutUint64(jmp[2:], uint64(uintptr(C.fp_entry())))
	jmp[10], jmp[11] = 0xff, 0xe0
	if err := applyPatch(target, setTransformOrig, jmp); err != nil {
		return fmt.Errorf("first person: %w", err)
	}
	for _, d := range []*detour{fovDetour, nearDetour, poseDetour} {
		if err := d.prepare(); err != nil {
			return err
		}
	}
	C.fp_set_trampolines(nil, fovDetour.tramp, nearDetour.tramp)
	C.fp_set_pose_trampoline(poseDetour.tramp)
	if err := poseDetour.install(C.fp_pose_entry()); err != nil {
		return err
	}
	if err := fovDetour.install(C.fp_fov_entry()); err != nil {
		return err
	}
	if err := nearDetour.install(C.fp_near_entry()); err != nil {
		return err
	}
	C.fp_enable(1)
	return nil
}

// firstPersonPitch limits looking down/up (degrees). angleOff >= 0 is the
// byte offset of the driver's pitch angle to clamp too (sign maps it to
// "up positive"); -1 clamps only the rendered view.
func firstPersonPitch(downDeg, upDeg float32, angleOff int, sign float32) {
	C.fp_pitch_config(C.float(downDeg), C.float(upDeg), C.int(angleOff), C.float(sign))
}

// firstPersonChest sets the chest bone and axis row used as torso direction,
// and the look-down limit when looking sideRefDeg away from the chest.
func firstPersonChest(boneIdx, axisRow int, downSideDeg, sideRefDeg float32) {
	C.fp_chest_config(C.int(boneIdx), C.int(axisRow), C.float(downSideDeg), C.float(sideRefDeg))
}

func firstPersonDriver() uint64 { return uint64(C.fp_driver()) }

// firstPersonView sets horizontal FOV (degrees) and near clip (cm) used in
// first person; 0 keeps the game's value.
func firstPersonView(fovDeg, nearCm float32) { C.fp_view_config(C.float(fovDeg), C.float(nearCm)) }

// firstPersonEye places the camera at (x, y, z) cm in the head bone's
// frame, blended with the view-direction offset (blend 0..1, 0 = off).
func firstPersonEye(x, y, z, blend float32) {
	C.fp_eye_config(C.float(x), C.float(y), C.float(z), C.float(blend))
}

// firstPersonHide collapses bones first..last (the head and face rig) each
// frame after the camera has used them; first < 0 = off.
func firstPersonHide(first, last int) { C.fp_hide_config(C.int(first), C.int(last)) }

// firstPersonPoseStats returns pose calls, player head hits, hits with a
// model-space buffer and head-attached skeletons since the last call (debug).
func firstPersonPoseStats() (calls, hits, model, attach int) {
	var c, h, m, a C.long
	C.fp_pose_stats(&c, &h, &m, &a)
	return int(c), int(h), int(m), int(a)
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
func firstPersonBody(on bool, idleDeg, moveDeg, turnDegPerSec float32) error {
	C.fp_body_config(C.float(idleDeg), C.float(moveDeg), C.float(turnDegPerSec))
	if !on {
		C.fp_body_enable(0)
		return rotDetour.remove()
	}
	if err := rotDetour.prepare(); err != nil {
		return fmt.Errorf("body: %w", err)
	}
	C.fp_set_trampolines(rotDetour.tramp, nil, nil)
	if err := rotDetour.install(C.fp_body_entry()); err != nil {
		return fmt.Errorf("body: %w", err)
	}
	C.fp_body_enable(1)
	return nil
}
