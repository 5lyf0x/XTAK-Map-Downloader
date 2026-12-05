package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func moveFixture(t *testing.T) (*App, *Job, string, string) {
	t.Helper()
	root := t.TempDir()
	profile := filepath.Join(root, "profile")
	if e := os.Mkdir(profile, 0755); e != nil {
		t.Fatal(e)
	}
	a, e := newApp(profile)
	if e != nil {
		t.Fatal(e)
	}
	src := filepath.Join(root, "original")
	dst := filepath.Join(root, "destination")
	for _, p := range []string{src, dst} {
		if e = os.Mkdir(p, 0755); e != nil {
			t.Fatal(e)
		}
	}
	a.state.Library = src
	if e = exclusiveText(filepath.Join(src, libraryMarker), a.libraryID); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(src, "Region", "map.mbtiles")
	if e = os.MkdirAll(filepath.Dir(path), 0755); e != nil {
		t.Fatal(e)
	}
	d, e := openDB(path, false)
	if e != nil {
		t.Fatal(e)
	}
	e = d.exec("CREATE TABLE metadata(name TEXT,value TEXT);INSERT INTO metadata VALUES('scheme','xyz');CREATE TABLE tiles(zoom_level INTEGER,tile_column INTEGER,tile_row INTEGER,tile_data BLOB);INSERT INTO tiles VALUES(8,2,3,x'010203');CREATE TABLE progress(k TEXT,v TEXT);INSERT INTO progress VALUES('checkpoint','456');")
	d.close()
	if e != nil {
		t.Fatal(e)
	}
	j := &Job{ID: "fixture", Path: path, Status: "Paused", Done: 1, RunKey: "checkpoint", DownloadSourceID: "provider", Source: Source{ID: "import-123", Name: "map", Scheme: "xyz"}, RetryTiles: []Tile{{8, 3, 4}}}
	a.state.Jobs = []*Job{j}
	if e = a.save(); e != nil {
		t.Fatal(e)
	}
	return a, j, src, dst
}
func waitMove(t *testing.T, a *App) MoveProgress {
	t.Helper()
	for i := 0; i < 1000; i++ {
		a.mu.Lock()
		busy, p := a.migrating, a.moveProgress
		a.mu.Unlock()
		if !busy {
			return p
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("move timeout")
	return MoveProgress{}
}
func TestLibraryMove(t *testing.T) {
	for _, keep := range []bool{false, true} {
		name := "remove-originals"
		if keep {
			name = "keep-backup"
		}
		t.Run(name, func(t *testing.T) {
			a, j, src, dst := moveFixture(t)
			orig := j.Path
			before, _, _ := hashFile(orig)
			snapshot, _ := json.Marshal(j)
			untracked := filepath.Join(src, "unregistered.mbtiles")
			os.WriteFile(untracked, []byte("leave untouched"), 0600)
			plan, _, e := a.planMove(dst, true)
			if e != nil || len(plan.Unregistered) != 1 || plan.Bytes <= 0 {
				t.Fatal(plan, e)
			}
			if e = a.startMove(dst, keep); e != nil {
				t.Fatal(e)
			}
			p := waitMove(t, a)
			if p.Phase != "Complete" || p.Total != p.Copied || p.Total != p.Verified {
				t.Fatal(p)
			}
			newPath := filepath.Join(dst, "Region", "map.mbtiles")
			if j.Path != newPath || a.state.Library != dst {
				t.Fatal(j, a.state.Library)
			}
			h, _, e := hashFile(newPath)
			if e != nil || h != before {
				t.Fatal("bytes changed", e)
			}
			v := *j
			v.Path = orig
			after, _ := json.Marshal(&v)
			if string(after) != string(snapshot) {
				t.Fatal("job changed")
			}
			if _, e = os.Stat(untracked); e != nil {
				t.Fatal(e)
			}
			_, e = os.Stat(orig)
			if keep && e != nil || !keep && !os.IsNotExist(e) {
				t.Fatal("incorrect original retention", e)
			}
			b, e := newApp(a.dir)
			if e != nil || b.libraryError() != nil || b.state.Library != dst || b.job(j.ID).Path != newPath {
				t.Fatal("restart", e)
			}
			if keep {
				oldID, _ := markerAt(src)
				if oldID == b.libraryID {
					t.Fatal("backup identity reused")
				}
			}
			if e = os.Rename(dst, dst+"-relettered"); e != nil {
				t.Fatal(e)
			}
			b, e = newApp(a.dir)
			if e != nil || b.libraryError() == nil {
				t.Fatal("missing volume not detected", e)
			}
			if _, e = os.Stat(dst); !os.IsNotExist(e) {
				t.Fatal("missing root recreated")
			}
			if keep {
				if e = b.relinkLibrary(src); e == nil {
					t.Fatal("stale backup accepted")
				}
			}
			if e = b.relinkLibrary(dst + "-relettered"); e != nil {
				t.Fatal(e)
			}
			if b.libraryError() != nil || b.job(j.ID).Path != filepath.Join(dst+"-relettered", "Region", "map.mbtiles") {
				t.Fatal("relink failed")
			}
		})
	}
}
func TestLibraryMoveRejectionAndRecovery(t *testing.T) {
	a, j, src, dst := moveFixture(t)
	orig := j.Path
	before, _, _ := hashFile(orig)
	os.WriteFile(filepath.Join(dst, "collision"), []byte("existing"), 0600)
	if e := a.startMove(dst, false); e == nil {
		t.Fatal("nonempty destination allowed")
	}
	os.Remove(filepath.Join(dst, "collision"))
	if e := a.startMove(src, false); e == nil {
		t.Fatal("same root allowed")
	}
	os.WriteFile(orig+"-journal", []byte("dirty"), 0600)
	if e := a.startMove(dst, false); e != nil {
		t.Fatal(e)
	}
	if p := waitMove(t, a); p.Phase != "Failed" {
		t.Fatal(p)
	}
	os.Remove(orig + "-journal")
	if e := os.Mkdir(filepath.Join(src, "nested"), 0755); e != nil {
		t.Fatal(e)
	}
	if e := a.startMove(filepath.Join(src, "nested"), false); e == nil {
		t.Fatal("nested destination allowed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a.migrating = true
	a.executeMove(ctx, dst, false)
	if a.moveProgress.Phase != "Cancelled" {
		t.Fatal(a.moveProgress)
	}
	if a.state.Library != src || j.Path != orig {
		t.Fatal("original profile changed")
	}
	h, _, e := hashFile(orig)
	if e != nil || h != before {
		t.Fatal("original damaged", e)
	}
	if e = a.writeMove(moveJournal{Old: src, New: dst, Phase: "Copying", OldID: a.libraryID, LibraryID: "uncommitted"}); e != nil {
		t.Fatal(e)
	}
	os.WriteFile(filepath.Join(dst, "partial"), []byte("incomplete"), 0600)
	b, e := newApp(a.dir)
	if e != nil || b.state.Library != src || b.moveProgress.Phase != "Recovered" {
		t.Fatal("journal recovery", e)
	}
	if _, e = os.Stat(filepath.Join(dst, "partial")); e != nil {
		t.Fatal("recovery deleted unverified file")
	}
}
