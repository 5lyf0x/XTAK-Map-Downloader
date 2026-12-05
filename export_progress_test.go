package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type cancellingReader struct {
	cancel context.CancelFunc
	done   bool
}

func (r *cancellingReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	r.done = true
	copy(p, []byte("test"))
	r.cancel()
	return 4, nil
}
func TestExportProgressCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	tr := &exportTracker{ctx: ctx, start: time.Now()}
	var b bytes.Buffer
	n, e := tr.transfer(&b, &cancellingReader{cancel: cancel}, "copy")
	if !errors.Is(e, context.Canceled) || n != 4 || tr.p.Copied != 4 {
		t.Fatal(n, e, tr.p)
	}
	d := t.TempDir()
	old := filepath.Join(d, "maps.zip")
	os.WriteFile(old, []byte("old archive"), 0600)
	if e = writeZip(old, Manifest{}, nil, tr); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	v, _ := os.ReadFile(old)
	if string(v) != "old archive" {
		t.Fatal("old zip changed")
	}
}
func TestUSBStagingPreservesPublishedMaps(t *testing.T) {
	d := t.TempDir()
	dest := filepath.Join(d, "usb")
	src := filepath.Join(d, "new.mbtiles")
	os.WriteFile(src, []byte("new tiles"), 0600)
	h := fmt.Sprintf("%x", sha256.Sum256([]byte("new tiles")))
	a := MapRecord{ID: "one", RegionID: "r", File: "one.mbtiles", Size: 9, SHA: h}
	b := MapRecord{ID: "two", RegionID: "r", File: "two.mbtiles", Size: 9, SHA: "wrong"}
	m := Manifest{Version: 1, Type: "XTAK-VEIL-MAPS", Regions: []RegionRecord{{ID: "r", Name: "Region", Maps: []MapRecord{a}}}}
	paths := map[string]string{"Region/one.mbtiles": src, "Region/two.mbtiles": src}
	if e := writeUSB(dest, m, paths); e != nil {
		t.Fatal(e)
	}
	root := filepath.Join(dest, "XTAK-VEIL-MAPS")
	old, _ := os.ReadFile(filepath.Join(root, "manifest.json"))
	p := filepath.Join(root, "Region", "one.mbtiles")
	os.WriteFile(src, []byte("NEW tiles"), 0600)
	m.Regions[0].Maps[0].SHA = fmt.Sprintf("%x", sha256.Sum256([]byte("NEW tiles")))
	m.Regions[0].Maps = append(m.Regions[0].Maps, b)
	if e := writeUSB(dest, m, paths); e == nil {
		t.Fatal("invalid second map accepted")
	}
	v, _ := os.ReadFile(p)
	if string(v) != "new tiles" {
		t.Fatal("published file replaced before all files verified")
	}
	v, _ = os.ReadFile(filepath.Join(root, "manifest.json"))
	if !bytes.Equal(v, old) {
		t.Fatal("manifest changed")
	}
	files, _ := filepath.Glob(filepath.Join(root, "Region", ".copy-*"))
	if len(files) > 0 {
		t.Fatal("temporary files leaked", files)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tr := &exportTracker{ctx: ctx, start: time.Now()}
	if e := writeUSB(dest, m, paths, tr); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	v, _ = os.ReadFile(p)
	if string(v) != "new tiles" {
		t.Fatal("cancel overwrote published file")
	}
}
