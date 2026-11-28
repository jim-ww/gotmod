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
void *fp_entry(void);
void *make_tramp(unsigned long long target, const unsigned char *prologue, int n);
void fp_set_trampolines(void *set_rot, void *set_fov, void *set_near);
void fp_view_config(float fov_deg, float clip, float aim_deg);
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

// detour is a function (found by name, or at addr with orig set) whose first n bytes (whole instructions, none
// rip-relative) are replaced by a jump to entry, with a trampoline so the
// replacement can call the original. The function is found by its sig.Game
// pattern, which must cover those n bytes without wildcards.
type detour struct {
	name  string
	n     int
	addr  uint64
	orig  []byte
	tramp unsafe.Pointer
}

// prepare finds the function and builds the trampoline. The C side must
// know it before install, since game threads may enter the hook as soon as
// the jump is written.
func (d *detour) prepare() error {
	if d.tramp != nil {
		return nil
	}
	if d.addr == 0 {
		a, err := addr(d.name)
		if err != nil {
			return err
		}
		if !fixedPrefix(d.name, d.n) {
			return fmt.Errorf("%s: pattern does not fix the %d detoured bytes", d.name, d.n)
		}
		orig, err := origBytes(a, d.n)
		if err != nil {
			return err
		}
		d.addr, d.orig = a, orig
	}
	d.tramp = C.make_tramp(C.ulonglong(d.addr), (*C.uchar)(unsafe.Pointer(&d.orig[0])), C.int(len(d.orig)))
	if d.tramp == nil {
		return fmt.Errorf("%s: cannot allocate trampoline", d.name)
	}
	return nil
}

func (d *detour) install(entry unsafe.Pointer) error {
	if d.tramp == nil {
		return fmt.Errorf("%s: not prepared", d.name)
	}
	return applyPatch(d.addr, d.orig, absJump(uint64(uintptr(entry)), len(d.orig)))
}

func (d *detour) remove() error {
	if d.tramp == nil {
		return nil
	}
	if orig, ok := originals[d.addr]; ok {
		return writeCode(d.addr, orig)
	}
	return nil
}

// prologue lengths: SetFov "push rbx; sub rsp,20h; ucomiss xmm1,[rcx+670h];
// mov rbx,rcx", SetNearClip "push rbx; sub rsp,20h; mov rax,[rcx];
// mov rbx,rcx; movss [rcx+664h],xmm1", pose "mov rax,rsp; push rbx;
// push r12; sub rsp,0b8h; mov [rax+18h],rbp", SetTargetRotation
// "mov [rsp+8],rbx; push rdi; sub rsp,70h; cmp byte [rcx+148h],1"
var (
	rotDetour  = &detour{name: "setTargetRot", n: 17}
	fovDetour  = &detour{name: "setFov", n: 16}
	nearDetour = &detour{name: "setNearClip", n: 20}
	poseDetour = &detour{name: "pose", n: 17}
)

// setTransformLen bytes of SetTransform are replaced by a jump to the
// plugin, which reimplements it.
const setTransformLen = 12

// firstPerson installs (on) or removes the SetTransform detour.
func firstPerson(on bool) error {
	if !on {
		C.fp_enable(0)
		for _, d := range []*detour{fovDetour, nearDetour, poseDetour} {
			if err := d.remove(); err != nil {
				return err
			}
		}
		target, err := addr("setTransform")
		if err != nil {
			return nil
		}
		if _, ok := originals[target]; !ok {
			return nil
		}
		return writeCode(target, originals[target])
	}
	var a [4]uint64
	for i, name := range []string{"setTransform", "camGlobal", "updateWorld", "driverRet"} {
		v, err := addr(name)
		if err != nil {
			return fmt.Errorf("first person: %w", err)
		}
		a[i] = v
	}
	target := a[0]
	if !fixedPrefix("setTransform", setTransformLen) {
		return fmt.Errorf("first person: setTransform pattern does not fix the patched bytes")
	}
	orig, err := origBytes(target, setTransformLen)
	if err != nil {
		return fmt.Errorf("first person: %w", err)
	}
	// optional parts: without them the game's FOV and near clip stay, and
	// the head is not hidden
	opt := []struct {
		d     *detour
		entry unsafe.Pointer
		what  string
	}{
		{poseDetour, C.fp_pose_entry(), "head hiding"},
		{fovDetour, C.fp_fov_entry(), "FOV"},
		{nearDetour, C.fp_near_entry(), "near clip"},
	}
	ready := make([]bool, len(opt))
	for i, o := range opt {
		if err := o.d.prepare(); err != nil {
			logf("first person: no %s: %v", o.what, err)
			continue
		}
		ready[i] = true
	}
	C.fp_set_trampolines(nil, fovDetour.tramp, nearDetour.tramp)
	C.fp_set_pose_trampoline(poseDetour.tramp)
	C.fp_init(C.ulonglong(a[1]), C.ulonglong(a[2]), C.ulonglong(a[3]))
	jmp := make([]byte, setTransformLen) // mov rax, imm64; jmp rax
	jmp[0], jmp[1] = 0x48, 0xb8
	binary.LittleEndian.PutUint64(jmp[2:], uint64(uintptr(C.fp_entry())))
	jmp[10], jmp[11] = 0xff, 0xe0
	if err := applyPatch(target, orig, jmp); err != nil {
		return fmt.Errorf("first person: %w", err)
	}
	for i, o := range opt {
		if !ready[i] {
			continue
		}
		if err := o.d.install(o.entry); err != nil {
			logf("first person: no %s: %v", o.what, err)
		}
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
// first person, 0 keeps the game's value, and the horizontal FOV at the
// game's strongest aiming zoom (0 = the game's own).
func firstPersonView(fovDeg, nearCm, aimDeg float32) {
	C.fp_view_config(C.float(fovDeg), C.float(nearCm), C.float(aimDeg))
}

// firstPersonEye places the camera at (x, y, z) cm in the head bone's
// frame, blended with the view-direction offset (blend 0..1, 0 = off).
func firstPersonEye(x, y, z, blend float32) {
	C.fp_eye_config(C.float(x), C.float(y), C.float(z), C.float(blend))
}

// firstPersonHide collapses bones first..last (the head and face rig) each
// frame after the camera has used them; first < 0 = off.
func firstPersonHide(first, last int) { C.fp_hide_config(C.int(first), C.int(last)) }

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
