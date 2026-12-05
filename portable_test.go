package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A filesystem-backed test double for WPD's object semantics. Object IDs change
// with rename, as devices may do. No claim that this exercises native COM.
type fakePortable struct {
	root        string
	corrupt     bool
	failPromote bool
	failRename  bool
	cancel      context.CancelFunc
	free, max   uint64
}

func (f *fakePortable) path(id string) string {
	if id == "DEVICE" {
		return f.root
	}
	return filepath.Join(f.root, filepath.FromSlash(id))
}
func (f *fakePortable) id(p string) string {
	v, _ := filepath.Rel(f.root, p)
	return filepath.ToSlash(v)
}
func (f *fakePortable) list(id string) ([]PortableObject, error) {
	xs, e := os.ReadDir(f.path(id))
	if e != nil {
		return nil, e
	}
	out := []PortableObject{}
	for _, x := range xs {
		s, e := x.Info()
		if e != nil {
			return nil, e
		}
		out = append(out, PortableObject{f.id(filepath.Join(f.path(id), x.Name())), x.Name(), x.IsDir(), id == "DEVICE" && x.IsDir(), uint64(s.Size())})
	}
	return out, nil
}
func (f *fakePortable) mkdir(id, name string) (string, error) {
	p := filepath.Join(f.path(id), name)
	return f.id(p), os.Mkdir(p, 0700)
}
func (f *fakePortable) capacity(string) (*Capacity, uint64, error) {
	return &Capacity{Total: 1 << 40, Free: f.free}, f.max, nil
}
func (f *fakePortable) put(parent, name string, r io.Reader, size int64, t *exportTracker, kind string) (string, error) {
	p := filepath.Join(f.path(parent), name)
	h, e := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return "", e
	}
	n, e := t.transfer(h, r, kind)
	h.Close()
	if e != nil {
		return "", e
	}
	if n != size {
		return "", io.ErrShortWrite
	}
	if f.cancel != nil && kind == "copy" {
		f.cancel()
	}
	return f.id(p), nil
}
func (f *fakePortable) read(id string, w io.Writer, t *exportTracker, kind string) (int64, error) {
	if f.corrupt && kind == "verify" {
		return t.transfer(w, bytes.NewReader([]byte("bad bytes")), kind)
	}
	h, e := os.Open(f.path(id))
	if e != nil {
		return 0, e
	}
	defer h.Close()
	return t.transfer(w, h, kind)
}
func (f *fakePortable) rename(id, name string) error {
	if f.failRename {
		return errors.New("rename unsupported")
	}
	if f.failPromote && strings.HasPrefix(filepath.Base(id), "xtak-probe-") && strings.HasSuffix(name, ".mbtiles") {
		f.failPromote = false
		return errors.New("injected commit error")
	}
	return os.Rename(f.path(id), filepath.Join(filepath.Dir(f.path(id)), name))
}
func (f *fakePortable) remove(id string) error { return os.Remove(f.path(id)) }
func fixturePortable(t *testing.T) (*fakePortable, PortablePath) {
	t.Helper()
	root := t.TempDir()
	if e := os.MkdirAll(filepath.Join(root, "Internal shared storage", "Maps"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.MkdirAll(filepath.Join(root, "SD card"), 0700); e != nil {
		t.Fatal(e)
	}
	return &fakePortable{root: root, free: 1 << 40}, PortablePath{Device: "fake-device", Parts: []string{"Internal shared storage", "Maps"}}
}
func portableMap(t *testing.T, id, filename, data string) (Manifest, map[string]string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), filename)
	if e := os.WriteFile(p, []byte(data), 0600); e != nil {
		t.Fatal(e)
	}
	m := Manifest{Version: 1, Type: "XTAK-VEIL-MAPS", Regions: []RegionRecord{{ID: "region", Name: "Southern California", Maps: []MapRecord{{ID: id, RegionID: "region", Name: id, File: filename, Size: int64(len(data)), SHA: fmt.Sprintf("%x", sha256.Sum256([]byte(data))), Status: "complete"}}}}}
	return m, map[string]string{"Southern California/" + filename: p}
}
func TestPortableFolderPaths(t *testing.T) {
	f, p := fixturePortable(t)
	for _, n := range []string{"", "..", "../x", "NUL.txt", "x.", "a/b", "a\\b", " a", "a\x00b"} {
		if validFolderName(n) {
			t.Fatal("accepted", n)
		}
	}
	for _, n := range []string{"Maps", "Offline Maps", "California 2026", "地図"} {
		if !validFolderName(n) {
			t.Fatal("rejected", n)
		}
	}
	folder, storage, e := resolvePortable(f, p)
	if e != nil || folder != "Internal shared storage/Maps" || storage != "Internal shared storage" {
		t.Fatal(folder, storage, e)
	}
	newID, e := ensurePortableFolder(f, folder, "Offline Maps")
	if e != nil {
		t.Fatal(e)
	}
	again, e := ensurePortableFolder(f, folder, "Offline Maps")
	if e != nil || again != newID {
		t.Fatal(again, e)
	}
	p.Parts = []string{"SD card"}
	if _, _, e = resolvePortable(f, p); e != nil {
		t.Fatal(e)
	}
	p.Parts = []string{"Missing"}
	if _, _, e = resolvePortable(f, p); e == nil {
		t.Fatal("missing folder accepted")
	}
	if _, e = parsePortablePath(`{"device":"a","parts":[".."]}`); e == nil {
		t.Fatal("traversal accepted")
	}
	local := t.TempDir()
	r, e := localBrowse(local, "Maps")
	if e != nil || len(r.Folders) != 1 || r.Folders[0] != "Maps" {
		t.Fatal(r, e)
	}
	if _, e = localBrowse(local, "Maps"); e == nil {
		t.Fatal("duplicate folder accepted")
	}
	if exportRoot(filepath.Join(local, "XTAK-VEIL-MAPS")) != filepath.Join(local, "XTAK-VEIL-MAPS") {
		t.Fatal("nested package")
	}
}
func TestPortableExportAndUpdate(t *testing.T) {
	f, p := fixturePortable(t)
	m, paths := portableMap(t, "terrain", "Terrain.mbtiles", "original data")
	tr := tracker(nil)
	if e := writePortableStore(f, p, m, paths, tr); e != nil {
		t.Fatal(e)
	}
	root := filepath.Join(f.root, "Internal shared storage", "Maps", "XTAK-VEIL-MAPS")
	v, _ := os.ReadFile(filepath.Join(root, "Southern California", "Terrain.mbtiles"))
	if string(v) != "original data" || tr.p.Copied != int64(len(v)) || tr.p.Verified != int64(len(v)) {
		t.Fatal(string(v), tr.p)
	}
	m2, paths2 := portableMap(t, "street", "Street.mbtiles", "street map")
	p.Parts = append(p.Parts, "XTAK-VEIL-MAPS")
	if e := writePortableStore(f, p, m2, paths2, tracker(nil)); e != nil {
		t.Fatal(e)
	}
	m3, paths3 := portableMap(t, "terrain", "Terrain.mbtiles", "new map content")
	if e := writePortableStore(f, p, m3, paths3, tracker(nil)); e != nil {
		t.Fatal(e)
	}
	raw, _ := os.ReadFile(filepath.Join(root, "manifest.json"))
	var got Manifest
	if json.Unmarshal(raw, &got) != nil || len(got.Regions) != 1 || len(got.Regions[0].Maps) != 2 {
		t.Fatal(string(raw))
	}
	if got.Regions[0].Maps[0].SHA != m3.Regions[0].Maps[0].SHA {
		t.Fatal("not updated")
	}
	for _, r := range got.Regions {
		for _, v := range r.Maps {
			h, n, e := digest(filepath.Join(root, r.Name, v.File))
			if e != nil || h != v.SHA || n != v.Size {
				t.Fatal(h, n, e)
			}
		}
	}
	sum, _ := os.ReadFile(filepath.Join(root, "SHA256SUMS"))
	if !bytes.Equal(sum, checksumText(got)) {
		t.Fatal("checksum list mismatch")
	}
	reg, _ := os.ReadFile(filepath.Join(root, "Southern California", "manifest.json"))
	if !bytes.Equal(reg, jsonBytes(got.Regions[0])) {
		t.Fatal("region manifest mismatch")
	}
	if _, e := os.Stat(filepath.Join(root, "XTAK-VEIL-MAPS")); !os.IsNotExist(e) {
		t.Fatal("duplicate root")
	}
	if e := filepath.Walk(root, func(path string, _ os.FileInfo, e error) error {
		if strings.HasPrefix(filepath.Base(path), "xtak-") {
			return fmt.Errorf("staging leak %s", path)
		}
		return e
	}); e != nil {
		t.Fatal(e)
	}
}
func TestPortableFailureSafety(t *testing.T) {
	f, p := fixturePortable(t)
	m, paths := portableMap(t, "terrain", "Terrain.mbtiles", "old bytes")
	if e := writePortableStore(f, p, m, paths, tracker(nil)); e != nil {
		t.Fatal(e)
	}
	root := filepath.Join(f.root, "Internal shared storage", "Maps", "XTAK-VEIL-MAPS")
	old, _ := os.ReadFile(filepath.Join(root, "manifest.json"))
	assertOld := func() {
		t.Helper()
		v, _ := os.ReadFile(filepath.Join(root, "Southern California", "Terrain.mbtiles"))
		raw, _ := os.ReadFile(filepath.Join(root, "manifest.json"))
		if string(v) != "old bytes" || !bytes.Equal(raw, old) {
			t.Fatal("previous published package changed", string(v))
		}
	}
	m2, paths2 := portableMap(t, "terrain", "Terrain.mbtiles", "new bytes")
	f.corrupt = true
	if e := writePortableStore(f, p, m2, paths2, tracker(nil)); e == nil {
		t.Fatal("corrupted read accepted")
	}
	assertOld()
	f.corrupt = false
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel
	if e := writePortableStore(f, p, m2, paths2, &exportTracker{ctx: ctx, start: time.Now()}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	assertOld()
	f.cancel = nil
	f.failRename = true
	if e := writePortableStore(f, p, m2, paths2, tracker(nil)); e == nil {
		t.Fatal("rename failure accepted")
	}
	assertOld()
	f.failRename = false
	f.failPromote = true
	if e := writePortableStore(f, p, m2, paths2, tracker(nil)); e == nil {
		t.Fatal("commit failure accepted")
	}
	assertOld()
	f.free = 1
	if e := writePortableStore(f, p, m2, paths2, tracker(nil)); e == nil {
		t.Fatal("insufficient storage accepted")
	}
	assertOld()
	f.free = 1 << 40
	f.max = 1
	if e := writePortableStore(f, p, m2, paths2, tracker(nil)); e == nil {
		t.Fatal("object limit ignored")
	}
	assertOld()
	f.max = 0
	backup := filepath.Join(root, "Southern California", "xtak-backup-fixture-Terrain.mbtiles.bak")
	os.WriteFile(backup, []byte("old backup"), 0600)
	if e := writePortableStore(f, p, m2, paths2, tracker(nil)); e == nil {
		t.Fatal("unresolved backup accepted")
	}
	assertOld()
	os.Remove(backup)
	os.WriteFile(filepath.Join(root, "manifest.json"), []byte("malformed"), 0600)
	if e := writePortableStore(f, p, m2, paths2, tracker(nil)); e == nil {
		t.Fatal("invalid manifest accepted")
	}
}
func TestPortableRememberAndLocalRoot(t *testing.T) {
	a := testApp(t)
	p := PortablePath{Device: "device-A", Parts: []string{"SD card", "Maps"}}
	if e := a.rememberDestination(p); e != nil {
		t.Fatal(e)
	}
	p2 := PortablePath{Device: "device-B", Parts: []string{"Internal shared storage", "Download"}}
	if e := a.rememberDestination(p2); e != nil {
		t.Fatal(e)
	}
	r := (&App{dir: a.dir}).readDestinations()
	if strings.Join(r[p.Device], "/") != "SD card/Maps" || strings.Join(r[p2.Device], "/") != "Internal shared storage/Download" {
		t.Fatal(r)
	}
	m, paths := portableMap(t, "map", "map.mbtiles", "tile fixture")
	root := filepath.Join(t.TempDir(), "XTAK-VEIL-MAPS")
	if e := writeUSB(root, m, paths); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(root, "manifest.json")); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(root, "XTAK-VEIL-MAPS")); !os.IsNotExist(e) {
		t.Fatal("nested local package")
	}
}
