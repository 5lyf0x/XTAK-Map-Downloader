package main

import (
	"context"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestImportedExpansion(t *testing.T) {
	for _, scheme := range []string{"xyz", "tms"} {
		t.Run(scheme, func(t *testing.T) {
			a := testApp(t)
			f := fixtureRegion(t, "Imported Region")
			img := pngFixture(t)
			var mu sync.Mutex
			calls := map[string]int{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				calls[r.URL.Path]++
				mu.Unlock()
				w.Write(img)
			}))
			defer srv.Close()
			provider, e := validateSource(Source{Name: "Esri - Clarity", URL: srv.URL + "/{z}/{x}/{y}", Min: 0, Max: 24, Format: "png", Scheme: "tms", Allowed: true, Workers: 2})
			if e != nil {
				t.Fatal(e)
			}
			a.state.Sources = append(a.state.Sources, provider)
			original := filepath.Join(t.TempDir(), "input.mbtiles")
			d, e := openDB(original, false)
			if e != nil {
				t.Fatal(e)
			}
			if e = d.exec("CREATE TABLE metadata(value TEXT,name TEXT); CREATE TABLE tiles(tile_data BLOB,tile_row INTEGER,zoom_level INTEGER,tile_column INTEGER); CREATE TABLE xtak_state(k TEXT PRIMARY KEY,v TEXT); INSERT INTO xtak_state VALUES('scanned','yes'); INSERT INTO metadata(name,value) VALUES('scheme'," + q(scheme) + "),('format','png'),('bounds','-180,-80,180,80'),('description','retain me')"); e != nil {
				t.Fatal(e)
			}
			var ts []Tile
			if e = spans(context.Background(), f, 6, 0, func(y, x0, x1 int64) error {
				for x := x0; x <= x1; x++ {
					ts = append(ts, Tile{6, x, y})
				}
				return nil
			}); e != nil || len(ts) < 2 {
				t.Fatal(e, len(ts))
			}
			first := ts[0]
			if e = d.tile(first.Z, first.X, storedRow(scheme, first), img); e != nil {
				t.Fatal(e)
			}
			d.close()
			if e = a.importMap(f, original, provider.Name, scheme); e != nil {
				t.Fatal(e)
			}
			j := a.state.Jobs[0]
			id, path, sid := j.ID, j.Path, j.Source.ID
			before, _, _ := digest(path)
			if _, e = a.addJob(f, provider, 6, 7, "normal"); e == nil || !strings.Contains(e.Error(), "Extend Zoom") {
				t.Fatal("expected actionable collision", e)
			}
			bad := provider
			bad.Format = "jpg"
			if _, e = a.extendImported(j, bad, 6, 7, "normal"); e == nil {
				t.Fatal("accepted bad format")
			}
			after, _, _ := digest(path)
			if before != after {
				t.Fatal("preflight modified map")
			}
			if _, e = a.extendImported(j, provider, 6, 7, "normal"); e != nil {
				t.Fatal(e)
			}
			if j.ID != id || j.Path != path || j.Source.ID != sid || len(a.state.Jobs) != 1 {
				t.Fatal("identity changed")
			}
			j.provider = provider
			if e = a.run(context.Background(), j); e != nil {
				t.Fatal(e)
			}
			mu.Lock()
			if calls[fmt.Sprintf("/%d/%d/%d", first.Z, first.X, storedRow("tms", first))] != 0 || len(calls) == 0 {
				t.Fatal("existing tile fetched or no extension", calls)
			}
			for _, x := range ts[1:] {
				if calls[fmt.Sprintf("/%d/%d/%d", x.Z, x.X, storedRow("tms", x))] != 1 {
					t.Fatal("missing coverage not fetched", x)
				}
			}
			mu.Unlock()
			d, e = openDB(path, true)
			if e != nil {
				t.Fatal(e)
			}
			v, _ := d.scalar(fmt.Sprintf("SELECT hex(tile_data) FROM tiles WHERE zoom_level=%d AND tile_column=%d AND tile_row=%d", first.Z, first.X, storedRow(scheme, first)))
			if v != strings.ToUpper(hex.EncodeToString(img)) {
				t.Fatal("original tile changed")
			}
			for _, x := range ts {
				v, _ = d.scalar(fmt.Sprintf("SELECT count(*) FROM tiles WHERE zoom_level=%d AND tile_column=%d AND tile_row=%d", x.Z, x.X, storedRow(scheme, x)))
				if v != "1" {
					t.Fatal("wrong row or duplicate", x, v)
				}
			}
			v, _ = d.scalar("SELECT value FROM metadata WHERE name='maxzoom'")
			if v != "7" {
				t.Fatal(v)
			}
			v, _ = d.scalar("SELECT value FROM metadata WHERE name='scheme'")
			if v != scheme {
				t.Fatal(v)
			}
			v, _ = d.scalar("SELECT value FROM metadata WHERE name='description'")
			if v != "retain me" {
				t.Fatal(v)
			}
			d.close()
			j.Status = "Complete"
			m, e := inspect(*j)
			if e != nil || m.ID != id || m.SourceID != sid || m.Scheme != scheme {
				t.Fatal(m, e)
			}
			mu.Lock()
			calls = map[string]int{}
			mu.Unlock()
			if _, e = a.addJob(f, provider, 7, 7, "refresh"); e != nil {
				t.Fatal(e)
			}
			if e = a.run(context.Background(), j); e != nil {
				t.Fatal(e)
			}
			mu.Lock()
			for p := range calls {
				if !strings.HasPrefix(p, "/7/") {
					t.Fatal("outside range refresh", p)
				}
			}
			mu.Unlock()
			if len(a.state.Jobs) != 1 || j.ID != id {
				t.Fatal("duplicate")
			}
			if e = a.save(); e != nil {
				t.Fatal(e)
			}
			a2, e := newApp(a.dir)
			if e != nil || a2.job(id).DownloadSourceID != provider.ID {
				t.Fatal("association not persisted", e)
			}
			if _, e = os.Stat(original); e != nil {
				t.Fatal(e)
			}
		})
	}
}
