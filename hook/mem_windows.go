package main

import (
	"syscall"
	"unsafe"
)

var (
	kernel32              = syscall.NewLazyDLL("kernel32.dll")
	user32                = syscall.NewLazyDLL("user32.dll")
	procVirtualQuery      = kernel32.NewProc("VirtualQuery")
	procReadProcessMemory = kernel32.NewProc("ReadProcessMemory")
	procWriteProcMemory   = kernel32.NewProc("WriteProcessMemory")
	procGetModuleHandleW  = kernel32.NewProc("GetModuleHandleW")
	procGetAsyncKeyState  = user32.NewProc("GetAsyncKeyState")
	procMessageBeep       = user32.NewProc("MessageBeep")
)

const (
	memCommit     = 0x1000
	memPrivate    = 0x20000
	pageReadWrite = 0x04
)

type memoryBasicInformation struct {
	BaseAddress       uintptr
	AllocationBase    uintptr
	AllocationProtect uint32
	PartitionID       uint16
	_                 uint16
	RegionSize        uintptr
	State             uint32
	Protect           uint32
	Type              uint32
	_                 uint32
}

type region struct{ base, size uintptr }

// writableRegions lists committed private read-write memory.
func writableRegions() []region {
	var out []region
	var mbi memoryBasicInformation
	for addr := uintptr(0x10000); addr < 0x7fffffff0000; {
		r, _, _ := procVirtualQuery.Call(addr, uintptr(unsafe.Pointer(&mbi)), unsafe.Sizeof(mbi))
		if r == 0 {
			break
		}
		if mbi.State == memCommit && mbi.Type == memPrivate && mbi.Protect == pageReadWrite {
			out = append(out, region{mbi.BaseAddress, mbi.RegionSize})
		}
		next := mbi.BaseAddress + mbi.RegionSize
		if next <= addr {
			break
		}
		addr = next
	}
	return out
}

// readMem copies game memory without risking an access violation.
func readMem(addr uintptr, buf []byte) bool {
	var n uintptr
	cur, _ := syscall.GetCurrentProcess()
	r, _, _ := procReadProcessMemory.Call(uintptr(cur), addr, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&n)))
	return r != 0 && n == uintptr(len(buf))
}

func exeBase() uintptr {
	r, _, _ := procGetModuleHandleW.Call(0)
	return r
}

func keyDown(vk int) bool {
	r, _, _ := procGetAsyncKeyState.Call(uintptr(vk))
	return r&0x8000 != 0
}

func beep() { procMessageBeep.Call(0xffffffff) }

// writeData writes game data memory without risking an access violation.
func writeData(addr uint64, b []byte) bool {
	if len(b) == 0 {
		return true
	}
	var n uintptr
	cur, _ := syscall.GetCurrentProcess()
	r, _, _ := procWriteProcMemory.Call(uintptr(cur), uintptr(addr), uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), uintptr(unsafe.Pointer(&n)))
	return r != 0 && n == uintptr(len(b))
}
