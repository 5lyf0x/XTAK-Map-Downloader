package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestLegacyFailureInspectionAndSelectiveRetry(t *testing.T) {
	a := testApp(t)
	p := filepath.Join(a.state.Library, "legacy.mbtiles")
	d, e := openDB(p, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = schema(d); e != nil {
		t.Fatal(e)
	}
	if e = d.exec("DROP TABLE xtak_fail_history; INSERT INTO xtak_fail VALUES(8,44,102,'failed','tile exceeds 2 MiB'),(8,45,102,'missing','HTTP 404'),(8,46,102,'failed','HTTP 500');"); e != nil {
		t.Fatal(e)
	}
	d.close()
	before, _ := os.ReadFile(p)
	page, e := readFailures(p, 0)
	if e != nil || page.Total != 3 || page.Rows[0].Reason != "tile exceeds 2 MiB" || page.Rows[0].Attempts != 0 || page.Rows[0].Last != "" {
		t.Fatal(page, e)
	}
	after, _ := os.ReadFile(p)
	if string(before) != string(after) {
		t.Fatal("inspection mutated DB")
	}
	d, e = openDB(p, false)
	if e != nil {
		t.Fatal(e)
	}
	f := fixtureRegion(t, "Fixture")
	img := pngFixture(t)
	var mu sync.Mutex
	calls := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.URL.Path)
		mu.Unlock()
		if strings.Contains(r.URL.Path, "/45/") {
			w.WriteHeader(404)
			return
		}
		w.Write(img)
	}))
	defer srv.Close()
	s := Source{Name: "Fixture", ID: "fixture", URL: srv.URL + "/{z}/{x}/{y}.png", Min: 0, Max: 24, Format: "png", Scheme: "xyz", Workers: 2, Allowed: true}
	j := &Job{ID: "fixture", Path: p, Region: f, Source: s, Lo: 8, Hi: 8, Mode: "normal", RetryTiles: []Tile{{8, 44, 102}, {8, 45, 102}}}
	if e = put(d, "xtak_state", "signature", "fixture/8/8/normal"); e != nil {
		t.Fatal(e)
	}
	if e = put(d, "xtak_state", "scanned", "yes"); e != nil {
		t.Fatal(e)
	}
	d.close()
	if e = validateSelection(p, j.RetryTiles); e != nil {
		t.Fatal(e)
	}
	if e = validateSelection(p, []Tile{{8, 44, 102}, {8, 44, 102}}); e == nil {
		t.Fatal("duplicate accepted")
	}
	if e = a.run(context.Background(), j); e != nil {
		t.Fatal(e)
	}
	page, e = readFailures(p, 0)
	if e != nil || page.Total != 2 || page.Rows[0].X != 45 || page.Rows[0].Attempts != 1 || page.Rows[0].Last == "" || page.Rows[1].X != 46 || page.Rows[1].Attempts != 0 {
		t.Fatal(page, e)
	}
	if len(calls) != 2 {
		t.Fatal(calls)
	}
	if e = validateSelection(p, []Tile{{8, 44, 102}}); e == nil {
		t.Fatal("resolved tile accepted")
	}
	j.RetryTiles = []Tile{{8, 45, 102}}
	if e = a.run(context.Background(), j); e != nil {
		t.Fatal(e)
	}
	page, e = readFailures(p, 0)
	if e != nil || page.Rows[0].Attempts != 2 {
		t.Fatal(page, e)
	}
	if j.Done != 1 || j.Failed != 1 || j.Missing != 1 {
		t.Fatal(j)
	}
}
