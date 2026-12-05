//go:build linux

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func openBrowser(u string) error { return exec.Command("xdg-open", u).Start() }
func drives() []Drive            { return []Drive{} }
func diskCapacity(p string) (*Capacity, error) {
	var s syscall.Statfs_t
	if e := syscall.Statfs(p, &s); e != nil {
		return nil, e
	}
	return &Capacity{Total: s.Blocks * uint64(s.Bsize), Free: s.Bavail * uint64(s.Bsize)}, nil
}
func freeSpace(p string) uint64 {
	c, e := diskCapacity(p)
	if e != nil {
		return 0
	}
	return c.Free
}
func fat32(string) bool { return false }

func lockProfile(dir string) (func(), error) {
	f, e := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, fmt.Errorf("downloader already running for this profile")
	}
	return func() { f.Close() }, nil
}

func replaceStateFile(from, to string) error {
	if e := os.Rename(from, to); e != nil {
		return e
	}
	if d, e := os.Open(filepath.Dir(to)); e == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func publishNewMap(from, to string) error {
	if e := os.Link(from, to); e != nil {
		return e
	}
	if d, e := os.Open(filepath.Dir(to)); e == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return os.Remove(from)
}

// Linux test/reference host only: cooperative advisory read lock, plus identity
// and sidecar checks. Windows uses mandatory deny-write/delete sharing.
func guardRead(path string) (func(), error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, e
	}
	return func() { _ = f.Close() }, nil
}

// Reference host has no Windows drive letter.
func libraryVolumeLabel(path string) string { return path }
