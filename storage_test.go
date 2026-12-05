package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStorageSnapshot(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "a.mbtiles")
	if e := os.WriteFile(p, make([]byte, 12345), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p+"-wal", make([]byte, 567), 0600); e != nil {
		t.Fatal(e)
	}
	jobs := []Job{{ID: "a", Path: p}, {ID: "b", Path: filepath.Join(root, "missing.mbtiles")}}
	s := storageSnapshot(root, jobs)
	if s.Maps["a"].Bytes != 12345 || s.Maps["a"].Sidecar != 567 || s.Bytes != 12912 || s.Unknown != 1 || s.Maps["b"].Status != "missing" || s.Capacity == nil || s.Capacity.Total == 0 {
		t.Fatalf("unexpected storage: %+v", s)
	}
	if e := os.Truncate(p, 25000); e != nil {
		t.Fatal(e)
	}
	s = storageSnapshot(root, jobs)
	if s.Maps["a"].Bytes != 25000 {
		t.Fatal(s)
	}
	if e := os.Remove(p + "-wal"); e != nil {
		t.Fatal(e)
	}
	if m := mapStorage(p); m.Sidecar != 0 {
		t.Fatal(m)
	}
}
func TestExportSpace(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "a.mbtiles")
	if e := os.WriteFile(p, make([]byte, 4096), 0600); e != nil {
		t.Fatal(e)
	}
	j := []Job{{ID: "a", Path: p}, {ID: "b", Path: p}}
	dest := filepath.Join(root, "nested", "maps.zip")
	cap := func(path string) (*Capacity, error) {
		if path != root {
			t.Fatalf("wrong capacity path %s", path)
		}
		return &Capacity{Total: 10000000, Free: 10000000}, nil
	}
	s := estimateExportSpace(j, dest, "zip", cap)
	if s.Error != "" || s.Selected != 8192 || s.Required <= s.Selected || s.Capacity == nil {
		t.Fatal(s)
	}
	low := func(string) (*Capacity, error) { return &Capacity{Total: 10000000, Free: 8192}, nil }
	if s := estimateExportSpace(j, dest, "zip", low); !strings.Contains(s.Error, "Insufficient") {
		t.Fatal(s)
	}
	zero := func(string) (*Capacity, error) { return &Capacity{Total: 10000000, Free: 0}, nil }
	if s := estimateExportSpace(j, dest, "zip", zero); !strings.Contains(s.Error, "Insufficient") {
		t.Fatal(s)
	}
	if s := estimateExportSpace(j, "relative", "usb", cap); !strings.Contains(s.Error, "absolute") {
		t.Fatal(s)
	}
	if s := estimateExportSpace(j, p, "usb", cap); !strings.Contains(s.Error, "directory") {
		t.Fatal(s)
	}
	if _, e := os.Stat(filepath.Dir(dest)); !os.IsNotExist(e) {
		t.Fatal("preflight created destination")
	}
	if e := os.Remove(p); e != nil {
		t.Fatal(e)
	}
	if s := estimateExportSpace(j, dest, "zip", cap); !strings.Contains(s.Error, "missing") {
		t.Fatal(s)
	}
}

func TestLibraryCapacityR11(t *testing.T) {
	a, _, src, dest := moveFixture(t)
	check := func(path string) {
		t.Helper()
		got := a.libraryCapacitySnapshot()
		want, err := diskCapacity(path)
		if err != nil || got.Path != path || got.Capacity == nil || got.Capacity.Total != want.Total || got.Volume == "" {
			t.Fatalf("capacity must be for %s: %+v, want %+v, err %v", path, got, want, err)
		}
	}
	check(src)
	// A different registered root must be observed, never the prior path or an export drive.
	if err := exclusiveText(filepath.Join(dest, libraryMarker), a.libraryID); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.state.Library = dest
	a.mu.Unlock()
	check(dest)
	if got := mapStorageSnapshot(nil); got.Capacity != nil {
		t.Fatal("map polling must not query volume capacity")
	}
	if err := os.Remove(filepath.Join(dest, libraryMarker)); err != nil {
		t.Fatal(err)
	}
	if got := a.libraryCapacitySnapshot(); got.Path != dest || got.Capacity != nil {
		t.Fatalf("unidentified library must not report disk space: %+v", got)
	}
	if err := os.Remove(dest); err != nil {
		t.Fatal(err)
	}
	if got := a.libraryCapacitySnapshot(); got.Path != dest || got.Capacity != nil {
		t.Fatalf("missing library must not fall back: %+v", got)
	}
}
