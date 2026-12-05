package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestR9NoOpMergeNoStaging(t *testing.T) {
	for _, pair := range [][2]string{{"tms", "tms"}, {"xyz", "xyz"}, {"tms", "xyz"}, {"xyz", "tms"}} {
		t.Run(pair[0]+"-"+pair[1], func(t *testing.T) {
			a := testApp(t)
			f := fixtureRegion(t, "R9 no-op")
			a.state.Custom = append(a.state.Custom, f)
			old := filepath.Join(t.TempDir(), "original.mbtiles")
			incoming := filepath.Join(t.TempDir(), "incoming.mbtiles")
			img := pngFixture(t)
			different := append(append([]byte(nil), img...), 0)
			tiles := []Tile{{5, 1, 2}, {7, 4, 8}, {16, 42, 77}, {17, 98, 17}}
			mergeFixture(t, old, pair[0], tiles, img)
			mergeFixture(t, incoming, pair[1], tiles[1:3], different)
			if e := a.importMap(f, old, "Clarity", pair[0]); e != nil {
				t.Fatal(e)
			}
			j := a.state.Jobs[0]
			before := *j
			oldHash, _, _ := digest(j.Path)
			inHash, _, _ := digest(incoming)
			st, _ := os.Stat(j.Path)
			req := ImportRequest{Path: incoming, Region: f.ID, Name: "Clarity", Scheme: pair[1], Action: "merge", Confirm: true}
			plan, e := a.importSpecMode(req, context.Background(), true)
			if e != nil || !plan.plan.Compared || plan.plan.Missing != 0 || plan.plan.Duplicates != 2 || plan.plan.MergeRequired != 0 || plan.oldHash != "" || plan.newHash != "" {
				t.Fatal(e, plan.plan)
			}
			progress := mergeRun(t, a, req)
			if progress.Phase != "Complete" || progress.Processed != 2 || progress.Duplicates != 2 || progress.Added != 0 || progress.CopyTotal != 0 || progress.Copied != 0 {
				t.Fatal(progress)
			}
			if !stableFile(j.Path, st) || !reflect.DeepEqual(before, *j) {
				t.Fatal("map record or file changed")
			}
			if h, _, _ := digest(j.Path); h != oldHash {
				t.Fatal("existing map changed")
			}
			if h, _, _ := digest(incoming); h != inHash {
				t.Fatal("incoming map changed")
			}
			if dirs, _ := filepath.Glob(filepath.Join(filepath.Dir(j.Path), ".r8-import-*")); len(dirs) != 0 {
				t.Fatal(dirs)
			}
			// Missing one coordinate: preview gives count and byte size, actual merge still uses r8 safeguards.
			d, e := openDB(incoming, false)
			if e != nil {
				t.Fatal(e)
			}
			if e = d.tile(9, 8, storedRow(pair[1], Tile{9, 8, 10}), img); e != nil {
				t.Fatal(e)
			}
			d.close()
			plan, e = a.importSpecMode(req, context.Background(), true)
			if e != nil || plan.plan.Missing != 1 || plan.plan.Duplicates != 2 || plan.plan.MissingBytes != int64(len(img)) || plan.plan.MergeRequired == 0 {
				t.Fatal(e, plan.plan)
			}
			progress = mergeRun(t, a, req)
			if progress.Phase != "Complete" || progress.Added != 1 || progress.Duplicates != 2 || progress.Copied == 0 {
				t.Fatal(progress)
			}
		})
	}
}
func TestR9StoredMetadata(t *testing.T) {
	a := testApp(t)
	f := fixtureRegion(t, "Metadata")
	a.state.Custom = append(a.state.Custom, f)
	p := filepath.Join(t.TempDir(), "source.mbtiles")
	img := pngFixture(t)
	mergeFixture(t, p, "tms", []Tile{{5, 1, 2}, {17, 2, 3}}, img)
	if e := a.importMap(f, p, "Map", "tms"); e != nil {
		t.Fatal(e)
	}
	j := a.state.Jobs[0]
	j.Lo = 17
	j.Hi = 17
	j.ActualRange = false
	jobs := []Job{*j}
	read := func() *storedMetadata {
		snapshot := storageSnapshot(a.state.Library, jobs)
		a.annotateStorage(&snapshot, jobs)
		return snapshot.Maps[j.ID].Metadata
	}
	wait := func(minimum int, count int64) {
		t.Helper()
		for i := 0; i < 300; i++ {
			v := read()
			if v != nil && v.Status == "ok" && v.Min == minimum && v.Max == 17 && v.Tiles == count {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("metadata did not reconcile", read())
	}
	wait(5, 2)
	d, e := openDB(j.Path, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = d.tile(4, 1, 2, img); e != nil {
		t.Fatal(e)
	}
	d.close()
	wait(4, 3)
	if j.Lo != 17 || j.Hi != 17 || j.ActualRange {
		t.Fatal("display cache changed requested range")
	}
}
func TestR9StreamingAndSkipExports(t *testing.T) {
	a := testApp(t)
	f := fixtureRegion(t, "Export R9")
	a.state.Custom = append(a.state.Custom, f)
	p := filepath.Join(t.TempDir(), "map.mbtiles")
	img := pngFixture(t)
	mergeFixture(t, p, "tms", []Tile{{5, 1, 2}, {17, 2, 3}}, img)
	if e := a.importMap(f, p, "Map", "tms"); e != nil {
		t.Fatal(e)
	}
	j := a.state.Jobs[0]
	size := mapStorage(j.Path).Bytes
	want, _, _ := digest(j.Path)
	dest := t.TempDir()
	usbPath := filepath.Join(dest, "XTAK-VEIL-MAPS", safeName(f.Properties.Name), filepath.Base(j.Path))
	portable, pp := fixturePortable(t)
	devicePath := filepath.Join(portable.root, "Internal shared storage", "Maps", "XTAK-VEIL-MAPS", safeName(f.Properties.Name), filepath.Base(j.Path))
	export := func(mode string) ExportProgress {
		t.Helper()
		tr := &exportTracker{ctx: context.Background(), start: time.Now(), p: ExportProgress{StreamHash: true}}
		defer tr.releaseGuards()
		if e := tr.init([]Job{*j}); e != nil {
			t.Fatal(e)
		}
		m, paths, e := groupRecords([]Job{*j}, tr)
		if e != nil {
			t.Fatal(e)
		}
		if tr.p.Prepared != 0 || m.Regions[0].Maps[0].SHA != "" {
			t.Fatal("unexpected preliminary hash")
		}
		switch mode {
		case "usb":
			e = writeUSB(dest, m, paths, tr)
		case "zip":
			e = writeZip(filepath.Join(dest, "maps.zip"), m, paths, tr)
		case "mtp":
			e = writePortableStore(portable, pp, m, paths, tr)
		}
		if e != nil {
			t.Fatal(e)
		}
		return tr.p
	}
	for _, mode := range []string{"usb", "zip", "mtp"} {
		pr := export(mode)
		if pr.Prepared != 0 || pr.Copied != size || pr.Verified != size || pr.Skipped != 0 {
			t.Fatal(mode, pr)
		}
	}
	for _, path := range []string{usbPath, devicePath} {
		h, _, e := digest(path)
		if e != nil || h != want {
			t.Fatal(path, h, e)
		}
		b, e := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(path)), "manifest.json"))
		var m Manifest
		if e != nil || json.Unmarshal(b, &m) != nil || m.Regions[0].Maps[0].SHA != want {
			t.Fatal("bad manifest", e, string(b))
		}
	}
	z, e := zip.OpenReader(filepath.Join(dest, "maps.zip"))
	if e != nil {
		t.Fatal(e)
	}
	for _, v := range z.File {
		if v.Name == "XTAK-VEIL-MAPS/manifest.json" {
			r, e := v.Open()
			if e != nil {
				t.Fatal(e)
			}
			var m Manifest
			if e = json.NewDecoder(r).Decode(&m); e != nil || m.Regions[0].Maps[0].SHA != want {
				t.Fatal(e, m)
			}
			r.Close()
		}
	}
	z.Close()
	for _, mode := range []string{"usb", "mtp"} {
		path := usbPath
		if mode == "mtp" {
			path = devicePath
		}
		before, _ := os.Stat(path)
		pr := export(mode)
		if pr.Copied != 0 || pr.Skipped != size || pr.SkippedMaps != 1 || pr.Verified != size || pr.Prepared != size {
			t.Fatal(mode, pr)
		}
		if !stableFile(path, before) {
			t.Fatal("unchanged map rewritten", mode)
		}
		// A matching manifest is not sufficient; same-length corrupt payload must be replaced.
		file, e := os.OpenFile(path, os.O_WRONLY, 0600)
		if e != nil {
			t.Fatal(e)
		}
		_, e = file.WriteAt([]byte{0, 0, 0, 0}, 0)
		file.Close()
		if e != nil {
			t.Fatal(e)
		}
		pr = export(mode)
		if pr.Copied != size || pr.Skipped != 0 || pr.Verified != size {
			t.Fatal("corrupt map skipped", mode, pr)
		}
		if h, _, _ := digest(path); h != want {
			t.Fatal("corrupt destination not repaired", mode)
		}
	}
}
func TestR9SourceChangedBeforeCopy(t *testing.T) {
	a := testApp(t)
	f := fixtureRegion(t, "R9 changed")
	a.state.Custom = append(a.state.Custom, f)
	p := filepath.Join(t.TempDir(), "source.mbtiles")
	mergeFixture(t, p, "tms", []Tile{{5, 1, 2}}, pngFixture(t))
	if e := a.importMap(f, p, "Map", "tms"); e != nil {
		t.Fatal(e)
	}
	j := a.state.Jobs[0]
	tr := &exportTracker{ctx: context.Background(), start: time.Now(), p: ExportProgress{StreamHash: true}}
	defer tr.releaseGuards()
	m, paths, e := groupRecords([]Job{*j}, tr)
	if e != nil {
		t.Fatal(e)
	}
	// Linux reference locking is advisory. A source change must still be detected.
	if e = os.Chtimes(j.Path, time.Now().Add(time.Hour), time.Now().Add(time.Hour)); e != nil {
		t.Skip("platform prevents source change", e)
	}
	if e = writeUSB(t.TempDir(), m, paths, tr); e == nil {
		t.Fatal("changed source accepted")
	}
}
func BenchmarkR9CoordinateComparison(b *testing.B) {
	root := b.TempDir()
	old := filepath.Join(root, "old.mbtiles")
	incoming := filepath.Join(root, "incoming.mbtiles")
	for _, p := range []string{old, incoming} {
		d, e := openDB(p, false)
		if e != nil {
			b.Fatal(e)
		}
		if e = schema(d); e != nil {
			b.Fatal(e)
		}
		if e = d.exec("WITH RECURSIVE seq(n) AS (SELECT 0 UNION ALL SELECT n+1 FROM seq WHERE n<19999) INSERT INTO tiles SELECT 17,n,42,zeroblob(4096) FROM seq"); e != nil {
			b.Fatal(e)
		}
		d.close()
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		n, _, ok, e := compareCoordinates(context.Background(), old, incoming, "tms", "tms", 20000)
		if e != nil || !ok || n != 0 {
			b.Fatal(fmt.Sprint(n, ok, e))
		}
	}
}
