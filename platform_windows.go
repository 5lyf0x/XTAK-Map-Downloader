//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var kernel = syscall.NewLazyDLL("kernel32.dll")

func openBrowser(u string) error {
	return exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", u).Start()
}
func drives() []Drive {
	r, _, _ := kernel.NewProc("GetLogicalDrives").Call()
	out := []Drive{}
	for i := 0; i < 26; i++ {
		if r&(1<<i) == 0 {
			continue
		}
		p := fmt.Sprintf("%c:\\", 'A'+i)
		s, _ := syscall.UTF16PtrFromString(p)
		t, _, _ := kernel.NewProc("GetDriveTypeW").Call(uintptr(unsafe.Pointer(s)))
		if t != 2 && t != 3 {
			continue
		}
		var label, fs [260]uint16
		ok, _, _ := kernel.NewProc("GetVolumeInformationW").Call(uintptr(unsafe.Pointer(s)), uintptr(unsafe.Pointer(&label[0])), 260, 0, 0, 0, uintptr(unsafe.Pointer(&fs[0])), 260)
		if ok == 0 {
			continue
		}
		c, err := diskCapacity(p)
		if err != nil {
			continue
		}
		out = append(out, Drive{p, syscall.UTF16ToString(label[:]), syscall.UTF16ToString(fs[:]), c.Free, t == 2, c.Total})
	}
	return out
}
func diskCapacity(p string) (*Capacity, error) {
	s, e := syscall.UTF16PtrFromString(p)
	if e != nil {
		return nil, e
	}
	var available, total uint64
	r, _, err := kernel.NewProc("GetDiskFreeSpaceExW").Call(uintptr(unsafe.Pointer(s)), uintptr(unsafe.Pointer(&available)), uintptr(unsafe.Pointer(&total)), 0)
	if r == 0 {
		return nil, err
	}
	return &Capacity{Total: total, Free: available}, nil
}
func freeSpace(p string) uint64 {
	c, e := diskCapacity(p)
	if e != nil {
		return 0
	}
	return c.Free
}
func fat32(p string) bool {
	for _, d := range drives() {
		if strings.HasPrefix(strings.ToUpper(p), strings.ToUpper(d.Path)) && strings.EqualFold(d.FS, "FAT32") {
			return true
		}
	}
	return false
}

func lockProfile(dir string) (func(), error) {
	p, e := filepath.Abs(dir)
	if e != nil {
		return nil, e
	}
	name, _ := syscall.UTF16PtrFromString("Local\\XTAK-VEIL-Maps-" + shortID(strings.ToLower(p)))
	h, _, err := kernel.NewProc("CreateMutexW").Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return nil, err
	}
	if err == syscall.Errno(183) {
		syscall.CloseHandle(syscall.Handle(h))
		return nil, fmt.Errorf("downloader already running for this profile")
	}
	return func() { syscall.CloseHandle(syscall.Handle(h)) }, nil
}

// Write-through atomic replacement for the profile and migration journal.
func replaceStateFile(from, to string) error {
	a, e := syscall.UTF16PtrFromString(from)
	if e != nil {
		return e
	}
	b, e := syscall.UTF16PtrFromString(to)
	if e != nil {
		return e
	}
	r, _, err := kernel.NewProc("MoveFileExW").Call(uintptr(unsafe.Pointer(a)), uintptr(unsafe.Pointer(b)), 0x1|0x8)
	if r == 0 {
		return err
	}
	return nil
}

func publishNewMap(from, to string) error {
	a, e := syscall.UTF16PtrFromString(from)
	if e != nil {
		return e
	}
	b, e := syscall.UTF16PtrFromString(to)
	if e != nil {
		return e
	}
	r, _, err := kernel.NewProc("MoveFileExW").Call(uintptr(unsafe.Pointer(a)), uintptr(unsafe.Pointer(b)), 0x8)
	if r == 0 {
		return err
	}
	return nil
}

// Hold a read handle that denies other processes write/delete access. Windows
// sharing is enforced by the filesystem; fail safely if a writer is open.
func guardRead(path string) (func(), error) {
	p, e := syscall.UTF16PtrFromString(path)
	if e != nil {
		return nil, e
	}
	h, e := syscall.CreateFile(p, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if e != nil {
		return nil, fmt.Errorf("cannot protect read-only file %s: %w", path, e)
	}
	return func() { _ = syscall.CloseHandle(h) }, nil
}

// Resolve the volume mount point rather than assuming the path's drive letter
// is the backing volume (a library can live inside a mounted-volume folder).
func libraryVolumeLabel(path string) string {
	p, e := syscall.UTF16PtrFromString(path)
	if e != nil {
		return ""
	}
	buf := make([]uint16, 32768)
	ok, _, _ := kernel.NewProc("GetVolumePathNameW").Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if ok == 0 {
		return ""
	}
	return strings.TrimRight(syscall.UTF16ToString(buf), "\\")
}
