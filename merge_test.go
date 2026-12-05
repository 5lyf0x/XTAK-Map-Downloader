package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func mergeFixture(t *testing.T, path, scheme string, tiles []Tile, data []byte) {
	t.Helper()
	d, e := openDB(path, false)
	if e != nil {
		t.Fatal(e)
	}
	defer d.close()
	if e = schema(d); e != nil {
		t.Fatal(e)
	}
	if e = d.exec("INSERT INTO metadata VALUES('format','png'),('scheme'," + q(scheme) + ")"); e != nil {
		t.Fatal(e)
	}
	for _, v := range tiles {
		if e = d.tile(v.Z, v.X, storedRow(scheme, v), data); e != nil {
			t.Fatal(e)
		}
	}
}
func mergeRun(t *testing.T, a *App, p ImportRequest) ImportProgress {
	t.Helper()
	a.mu.Lock()
	e := a.startImport(p)
	a.mu.Unlock()
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 600; i++ {
		a.mu.Lock()
		active, pr := a.importing, a.importProgress
		a.mu.Unlock()
		if !active {
			return pr
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("import did not finish")
	return ImportProgress{}
}
func TestImportMergeR8(t *testing.T) {
	for _, pair := range [][2]string{{"tms", "tms"}, {"xyz", "xyz"}, {"tms", "xyz"}, {"xyz", "tms"}} {
		t.Run(pair[0]+"-"+pair[1], func(t *testing.T) {
			a := testApp(t)
			f := fixtureRegion(t, "Merge Region")
			a.state.Custom = append(a.state.Custom, f)
			img := pngFixture(t)
			incomingImg := append(append([]byte(nil), img...), 0) // distinct valid image bytes (trailing byte)
			oldFile := filepath.Join(t.TempDir(), "old.mbtiles")
			newFile := filepath.Join(t.TempDir(), "incoming.mbtiles")
			oldTiles := []Tile{{17, 101, 42}, {15, 12, 10}}
			newTiles := []Tile{{15, 12, 10}, {15, 12, 11}}
			for z := 7; z <= 16; z++ {
				newTiles = append(newTiles, Tile{z, 1, 2})
			}
			mergeFixture(t, oldFile, pair[0], oldTiles, img)
			mergeFixture(t, newFile, pair[1], newTiles, incomingImg)
			if e := a.importMap(f, oldFile, "Esri - Clarity", pair[0]); e != nil {
				t.Fatal(e)
			}
			j := a.state.Jobs[0]
			id, path := j.ID, j.Path
			provider := Source{ID: "fixture-source", Name: "Esri - Clarity", Format: "png", Scheme: "xyz", Allowed: true}
			a.state.Sources = append(a.state.Sources, provider)
			j.DownloadSourceID = provider.ID
			d, e := openDB(path, false)
			if e != nil {
				t.Fatal(e)
			}
			if e = trackingSchema(d); e != nil {
				t.Fatal(e)
			}
			if e = d.exec("INSERT INTO xtak_fail VALUES(15,12,11,'failed','resolve'),(17,12,11,'failed','retain'); INSERT INTO xtak_fail_history VALUES(15,12,11,2,'now'),(17,12,11,3,'now'); INSERT OR REPLACE INTO xtak_state VALUES('r6_import_owner'," + q(j.ID+":"+provider.ID) + ")"); e != nil {
				t.Fatal(e)
			}
			d.close()
			if e = a.save(); e != nil {
				t.Fatal(e)
			}
			inHash, _, _ := digest(newFile)
			oldHash, _, _ := digest(path)
			p := ImportRequest{Path: newFile, Region: f.ID, Name: "Esri - Clarity", Scheme: pair[1], Action: "merge", Confirm: true}
			spec, e := a.importSpec(p)
			if e != nil || !spec.plan.CanMerge || !spec.plan.Registered {
				t.Fatal(e, spec.plan)
			}
			p.Confirm = false
			pr := mergeRun(t, a, p)
			if pr.Phase != "Failed" {
				t.Fatal(pr)
			}
			if h, _, _ := digest(path); h != oldHash {
				t.Fatal("unconfirmed merge modified map")
			}
			p.Confirm = true
			pr = mergeRun(t, a, p)
			if pr.Phase != "Complete" || pr.Added != 11 || pr.Duplicates != 1 {
				t.Fatal(pr)
			}
			j = a.state.Jobs[0]
			if j.ID != id || j.Path != path || j.DownloadSourceID != provider.ID || j.ActualMin != 7 || j.ActualMax != 17 || j.Done != 13 || j.Lo != 15 || j.Hi != 17 || j.Failed != 1 {
				t.Fatal(j)
			}
			if h, _, _ := digest(newFile); h != inHash {
				t.Fatal("incoming changed")
			}
			d, e = openDB(path, true)
			if e != nil {
				t.Fatal(e)
			}
			for _, v := range append(oldTiles, newTiles...) {
				want := incomingImg
				if v == oldTiles[0] || v == oldTiles[1] {
					want = img
				}
				got, e := d.scalar(fmt.Sprintf("SELECT hex(tile_data) FROM tiles WHERE zoom_level=%d AND tile_column=%d AND tile_row=%d", v.Z, v.X, storedRow(pair[0], v)))
				if e != nil || got != stringsUpper(hex.EncodeToString(want)) {
					t.Fatal(v, e, "tile mismatch")
				}
			}
			d.close()
			h, _, _ := digest(path)
			pr = mergeRun(t, a, p)
			if pr.Phase != "Complete" || pr.Added != 0 {
				t.Fatal(pr)
			}
			if v, _, _ := digest(path); v != h {
				t.Fatal("no-op merge changed file")
			}
			a2, e := newApp(a.dir)
			if e != nil || a2.state.Jobs[0].ID != id || a2.state.Jobs[0].Done != 13 {
				t.Fatal(e)
			}
		})
	}
}
func stringsUpper(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'a' && c <= 'f' {
			b[i] = c - 32
		}
	}
	return string(b)
}
func TestImportRecoveryR8(t *testing.T) {
	a := testApp(t)
	f := fixtureRegion(t, "Recover Region")
	a.state.Custom = append(a.state.Custom, f)
	src := filepath.Join(t.TempDir(), "fixture.mbtiles")
	mergeFixture(t, src, "tms", []Tile{{7, 1, 2}}, pngFixture(t))
	p := ImportRequest{Path: src, Region: f.ID, Name: "New Map", Scheme: "tms", Action: "import"}
	pr := mergeRun(t, a, p)
	if pr.Phase != "Complete" {
		t.Fatal(pr)
	}
	j := *a.state.Jobs[0]
	h, _, _ := digest(j.Path)
	j.Message = "Recovered from journal"
	journal := importJournal{LibraryID: a.libraryID, OldHash: "old", NewHash: h, Job: j}
	b, _ := json.Marshal(journal)
	if e := atomicWrite(a.importJournalPath(), b); e != nil {
		t.Fatal(e)
	}
	a2, e := newApp(a.dir)
	if e != nil || a2.state.Jobs[0].Message != j.Message {
		t.Fatal(e)
	}
	if _, e = os.Stat(a.importJournalPath()); !os.IsNotExist(e) {
		t.Fatal("journal retained")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	before, _, _ := digest(j.Path)
	p.Action = "merge"
	p.Confirm = true
	pr = ImportProgress{}
	if e = a2.executeImport(ctx, p, &pr, func() {}); e == nil {
		t.Fatal("cancel accepted")
	}
	after, _, _ := digest(j.Path)
	if before != after {
		t.Fatal("cancel changed map")
	}
}

func TestMergeBatchesAndCancellationR8(t *testing.T) {
	a := testApp(t)
	f := fixtureRegion(t, "Batch Region")
	a.state.Custom = append(a.state.Custom, f)
	img := pngFixture(t)
	old := filepath.Join(t.TempDir(), "old.mbtiles")
	incoming := filepath.Join(t.TempDir(), "incoming.mbtiles")
	mergeFixture(t, old, "tms", []Tile{{17, 10, 20}}, img)
	d, e := openDB(incoming, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = schema(d); e != nil {
		t.Fatal(e)
	}
	if e = d.exec("INSERT INTO metadata VALUES('format','png'),('scheme','xyz')"); e != nil {
		t.Fatal(e)
	}
	if e = d.tx(func() error {
		for x := int64(0); x < 5000; x++ {
			if e := d.tile(16, x, 20, img); e != nil {
				return e
			}
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	d.close()
	if e = a.importMap(f, old, "Batch Map", "tms"); e != nil {
		t.Fatal(e)
	}
	j := a.state.Jobs[0]
	before, _, _ := digest(j.Path)
	sourceBefore, _, _ := digest(incoming)
	p := ImportRequest{Path: incoming, Region: f.ID, Name: "Batch Map", Scheme: "xyz", Action: "merge", Confirm: true}
	ctx, cancel := context.WithCancel(context.Background())
	pr := ImportProgress{}
	e = a.executeImport(ctx, p, &pr, func() {
		if pr.Phase == "Merging" && pr.Processed >= 2048 {
			cancel()
		}
	})
	if e == nil || pr.Added != 2048 {
		t.Fatal(e, pr)
	}
	if h, _, _ := digest(j.Path); h != before {
		t.Fatal("cancel after batch changed original")
	}
	if h, _, _ := digest(incoming); h != sourceBefore {
		t.Fatal("cancel changed USB")
	}
	pr = mergeRun(t, a, p)
	if pr.Phase != "Complete" || pr.Added != 5000 || a.state.Jobs[0].Done != 5001 {
		t.Fatal(pr)
	}
	// Preserve source mismatch protection and separate filename behavior.
	p.SourceID = "missing"
	if _, e = a.importSpec(p); e == nil {
		t.Fatal("unknown provider accepted")
	}
	p.SourceID = ""
	p.Name = "Separate Map"
	p.Action = "import"
	pr = mergeRun(t, a, p)
	if pr.Phase != "Complete" || len(a.state.Jobs) != 2 {
		t.Fatal(pr)
	}
	// Registered file cannot be replaced without extra confirmation.
	p.Name = "Batch Map"
	p.Action = "replace"
	p.Scheme = "xyz"
	pr = mergeRun(t, a, p)
	if pr.Phase != "Failed" {
		t.Fatal(pr)
	}
}
