package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRegionParity(t *testing.T) {
	fs, e := regions()
	if e != nil {
		t.Fatal(e)
	}
	m := map[string]Feature{}
	for _, f := range fs {
		m[f.ID] = f
	}
	for _, id := range []string{"CA-N", "CA-C", "CA-S", "AK", "HI"} {
		if _, ok := m[id]; !ok {
			t.Fatal(id)
		}
	}
	var refs []struct {
		ID       string `json:"id"`
		Z        int    `json:"z"`
		Tiles    int64  `json:"tiles"`
		SpanHash string `json:"spanHash"`
	}
	raw, e := os.ReadFile("tests/fixtures/reference-spans.json")
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(raw, &refs); e != nil {
		t.Fatal(e)
	}
	for _, r := range refs {
		h := sha256.New()
		var n int64
		e := spans(context.Background(), m[r.ID], r.Z, 0, func(y, a, b int64) error { fmt.Fprintf(h, "%d,%d,%d\n", y, a, b); n += b - a + 1; return nil })
		if e != nil || n != r.Tiles || fmt.Sprintf("%x", h.Sum(nil)) != r.SpanHash {
			t.Errorf("%s Z%d: tiles %d expected %d; span equality %t; %v", r.ID, r.Z, n, r.Tiles, fmt.Sprintf("%x", h.Sum(nil)) == r.SpanHash, e)
		}
	}
}
func TestXMLCompatibility(t *testing.T) {
	for _, p := range []string{"sources/USGS-Imagery.xml", "sources/USGS-Topo.xml", "tests/fixtures/google_terrain.xml", "tests/fixtures/esri_world_topo.xml"} {
		b, e := os.ReadFile(p)
		if e != nil {
			t.Fatal(e)
		}
		s, e := parseXML(b)
		if e != nil {
			t.Fatal(p, e)
		}
		if s.Allowed || s.ID == "" || strings.Contains(s.URL, "{$") {
			t.Fatal(s)
		}
		r, e := parseXML(s.xml())
		if e != nil || r.ID != s.ID || r.Min != s.Min || r.Max != s.Max || r.Attribution != s.Attribution {
			t.Fatal("roundtrip", e)
		}
	}
	s, e := parseXML([]byte(`<CUSTOMMAPSOURCE><NAME>TMS</NAME><url>https://{s}.example.com/{$z}/{$x}/{$y}.png?a=1&amp;b=2</url><invertedY>true</invertedY><maxZoom>24</maxZoom><copyright>Example</copyright></CUSTOMMAPSOURCE>`))
	if e != nil || s.tileURL(3, 1, 2) != "https://a.example.com/3/1/5.png?a=1&b=2" || s.Attribution != "Example" {
		t.Fatal(s, e)
	}
	for _, v := range []string{`<!DOCTYPE x [<!ENTITY y SYSTEM "file:///etc/passwd">]><customMapSource/>`, `<other/>`, `<customMapSource><name>x</name><url>file:///{z}/{x}/{y}</url></customMapSource>`, `<customMapSource><name>x</name><url>https://example.com/{z}/{x}/{y}</url><tileSize>512</tileSize></customMapSource>`, `<customMapSource><name>x</name><url>https://user:secret@example.com/{z}/{x}/{y}</url></customMapSource>`} {
		if _, e := parseXML([]byte(v)); e == nil {
			t.Fatalf("accepted invalid %s", v)
		}
	}
}
func pngFixture(t *testing.T) []byte {
	im := image.NewRGBA(image.Rect(0, 0, 256, 256))
	for y := 0; y < 256; y++ {
		for x := 0; x < 256; x++ {
			im.SetRGBA(x, y, color.RGBA{uint8(x), uint8(y), 100, 255})
		}
	}
	var b bytes.Buffer
	if e := png.Encode(&b, im); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func fixtureRegion(t *testing.T, name string) Feature {
	f, e := validCustom(name, []Point{{-120, 30}, {-95, 30}, {-95, 45}, {-120, 45}})
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func testApp(t *testing.T) *App {
	dir := t.TempDir()
	a, e := newApp(dir)
	if e != nil {
		t.Fatal(e)
	}
	a.state.Library = filepath.Join(dir, "library")
	if e = os.MkdirAll(a.state.Library, 0755); e != nil {
		t.Fatal(e)
	}
	if e = a.adoptTestLibrary(); e != nil {
		t.Fatal(e)
	}
	return a
}
func (a *App) adoptTestLibrary() error {
	return exclusiveText(filepath.Join(a.state.Library, libraryMarker), a.libraryID)
}
func TestHighZoomStreaming(t *testing.T) {
	f, e := validCustom("Tiny", []Point{{-118.1, 34.1}, {-118.09999, 34.1}, {-118.09999, 34.10001}, {-118.1, 34.10001}})
	if e != nil {
		t.Fatal(e)
	}
	if e = validZoom(20, 24); e != nil {
		t.Fatal(e)
	}
	if e = validZoom(0, 45); e == nil {
		t.Fatal("precision boundary missing")
	}
	var n int64
	e = spans(context.Background(), f, 24, 0, func(_, a, b int64) error { n += b - a + 1; return nil })
	if e != nil || n < 1 || n > 100 {
		t.Fatal(n, e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e = spans(ctx, f, 44, 0, func(_, _, _ int64) error { t.Fatal("cancel ignored"); return nil })
	if !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func TestDownloadResumeRetryAndExport(t *testing.T) {
	img := pngFixture(t)
	var mu sync.Mutex
	calls := map[string]int{}
	phase := 0
	var firstRow string
	var missingPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls[r.URL.Path]++
		parts := strings.Split(r.URL.Path, "/")
		row := parts[len(parts)-1]
		if firstRow == "" {
			firstRow = row
		}
		p := phase
		miss := false
		if p == 1 && missingPath == "" {
			missingPath = r.URL.Path
		}
		miss = p == 1 && r.URL.Path == missingPath
		mu.Unlock()
		if p == 0 && row != firstRow {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(429)
			return
		}
		if miss {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Write(img)
	}))
	defer srv.Close()
	s, e := validateSource(Source{Name: "Authorized PNG", URL: srv.URL + "/{z}/{x}/{y}", Min: 0, Max: 24, Format: "png", Scheme: "xyz", Allowed: true, Workers: 4})
	if e != nil {
		t.Fatal(e)
	}
	a := testApp(t)
	a.state.Sources = append(a.state.Sources, s)
	f := fixtureRegion(t, "Test Region")
	j, e := a.addJob(f, s, 6, 6, "normal")
	if e != nil {
		t.Fatal(e)
	}
	if e = a.run(context.Background(), j); !errors.Is(e, errPause) {
		t.Fatalf("expected 429 pause: %v", e)
	}
	if j.Done <= 0 {
		t.Fatal("first row not committed")
	}
	d, e := openDB(j.Path, true)
	if e != nil {
		t.Fatal(e)
	}
	rows, e := d.query("SELECT zoom_level,tile_column,tile_row FROM tiles")
	d.close()
	if e != nil {
		t.Fatal(e)
	}
	stored := []string{}
	for _, r := range rows {
		var z int
		var x, y int64
		fmt.Sscan(r[0], &z)
		fmt.Sscan(r[1], &x)
		fmt.Sscan(r[2], &y)
		stored = append(stored, fmt.Sprintf("/%d/%d/%d", z, x, (int64(1)<<z)-1-y))
	}
	mu.Lock()
	phase = 1
	calls = map[string]int{}
	mu.Unlock()
	if e = a.run(context.Background(), j); e != nil {
		t.Fatal(e)
	}
	if j.Missing != 1 || j.Failed != 0 {
		t.Fatalf("unresolved counts: %d/%d", j.Failed, j.Missing)
	}
	mu.Lock()
	for _, p := range stored {
		if calls[p] != 0 {
			t.Errorf("redownloaded committed tile %s", p)
		}
	}
	phase = 2
	calls = map[string]int{}
	mu.Unlock()
	if e = a.run(context.Background(), j); e != nil {
		t.Fatal(e)
	}
	if j.Missing != 0 || j.Failed != 0 {
		t.Fatal(j.Missing, j.Failed)
	}
	mu.Lock()
	if len(calls) != 1 || calls[missingPath] != 1 {
		t.Errorf("retry downloaded unexpected tiles: %v", calls)
	}
	calls = map[string]int{}
	mu.Unlock()
	if j.Done != int64(estimate(f, 6, 6)) {
		t.Fatal(j.Done, estimate(f, 6, 6))
	}
	j.Status = "Complete"
	j.Updated = now() // expansion, existing zoom is skipped
	j2, e := a.addJob(f, s, 6, 7, "normal")
	if e != nil {
		t.Fatal(e)
	}
	if e = a.run(context.Background(), j2); e != nil {
		t.Fatal(e)
	}
	mu.Lock()
	for p := range calls {
		if strings.HasPrefix(p, "/6/") {
			t.Errorf("expansion redownloaded %s", p)
		}
	}
	mu.Unlock()
	if j2.Done != int64(estimate(f, 6, 7)) {
		t.Fatal(j2.Done, estimate(f, 6, 7))
	}
	j2.Status = "Complete"
	j2.Updated = now()
	m, paths, e := groupRecords([]Job{*j2})
	if e != nil {
		t.Fatal(e)
	}
	if len(m.Regions) != 1 || m.Regions[0].Maps[0].Scheme != "tms" {
		t.Fatal(m)
	}
	dest := filepath.Join(a.dir, "maps.zip")
	if e = writeZip(dest, m, paths); e != nil {
		t.Fatal(e)
	}
	zr, e := zip.OpenReader(dest)
	if e != nil {
		t.Fatal(e)
	}
	defer zr.Close()
	want := map[string]bool{"XTAK-VEIL-MAPS/manifest.json": true, "XTAK-VEIL-MAPS/SHA256SUMS": true, "XTAK-VEIL-MAPS/Test Region/manifest.json": true, "XTAK-VEIL-MAPS/Test Region/Authorized PNG.mbtiles": true}
	for _, v := range zr.File {
		if !want[v.Name] {
			t.Fatal(v.Name)
		}
		delete(want, v.Name)
		r, e := v.Open()
		if e != nil {
			t.Fatal(e)
		}
		h := sha256.New()
		_, e = io.Copy(h, r)
		r.Close()
		if e != nil {
			t.Fatal(e)
		}
		if strings.HasSuffix(v.Name, ".mbtiles") && fmt.Sprintf("%x", h.Sum(nil)) != m.Regions[0].Maps[0].SHA {
			t.Fatal("hash mismatch")
		}
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
	usb := filepath.Join(a.dir, "USB")
	if e = writeUSB(usb, m, paths); e != nil {
		t.Fatal(e)
	}
	p := filepath.Join(usb, "XTAK-VEIL-MAPS", "Test Region", "Authorized PNG.mbtiles")
	h, _, e := digest(p)
	if e != nil || h != m.Regions[0].Maps[0].SHA {
		t.Fatal(h, e)
	}
	if e = copyVerified(j.Path, p, "wrong hash", m.Regions[0].Maps[0].Size); e == nil {
		t.Fatal("bad hash accepted")
	}
	h2, _, _ := digest(p)
	if h != h2 {
		t.Fatal("existing map changed on failed replacement")
	}
	other := *j2
	other.Region = fixtureRegion(t, "Other Region")
	other.ID = "different-id"
	other.Path = filepath.Join(a.dir, "Other.mbtiles")
	if e = copyVerified(j.Path, other.Path, m.Regions[0].Maps[0].SHA, m.Regions[0].Maps[0].Size); e != nil {
		t.Fatal(e)
	}
	m2, paths2, e := groupRecords([]Job{other})
	if e != nil {
		t.Fatal(e)
	}
	if e = writeUSB(usb, m2, paths2); e != nil {
		t.Fatal(e)
	}
	var combined Manifest
	b, _ := os.ReadFile(filepath.Join(usb, "XTAK-VEIL-MAPS", "manifest.json"))
	if e = json.Unmarshal(b, &combined); e != nil || len(combined.Regions) != 2 {
		t.Fatal(e, combined)
	}
	if out := os.Getenv("VEIL_TEST_MAP"); out != "" {
		if e = copyVerified(j.Path, out, m.Regions[0].Maps[0].SHA, m.Regions[0].Maps[0].Size); e != nil {
			t.Fatal(e)
		}
	}
}
func TestPersistenceAndAuth(t *testing.T) {
	a := testApp(t)
	a.token = "known-token"
	s := a.state.Sources[0]
	f := fixtureRegion(t, "No permit")
	if _, e := a.addJob(f, s, 2, 2, "normal"); e == nil {
		t.Fatal("no authorization")
	}
	s.Allowed = true
	a.state.Sources[0] = s
	j, e := a.addJob(f, s, 2, 2, "normal")
	if e != nil {
		t.Fatal(e)
	}
	j.Status = "Downloading"
	if e = a.save(); e != nil {
		t.Fatal(e)
	}
	b, e := newApp(a.dir)
	if e != nil {
		t.Fatal(e)
	}
	if b.state.Jobs[0].Status != "Queued" {
		t.Fatal(b.state.Jobs[0].Status)
	}
	b.state.AutoResume = false
	b.state.Jobs[0].Status = "Downloading"
	if e = b.save(); e != nil {
		t.Fatal(e)
	}
	c, e := newApp(a.dir)
	if e != nil || c.state.Jobs[0].Status != "Paused" {
		t.Fatal(e)
	}
	h := a.handler("127.0.0.1:1234")
	for _, tt := range []struct {
		host, token, origin string
		status              int
	}{{"evil.test", "known-token", "", 403}, {"127.0.0.1:1234", "", "", 403}, {"127.0.0.1:1234", "known-token", "http://evil.test", 403}, {"127.0.0.1:1234", "known-token", "", 200}} {
		r := httptest.NewRequest("GET", "http://"+tt.host+"/api/state", nil)
		r.Header.Set("X-XTAK-Token", tt.token)
		r.Header.Set("Origin", tt.origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tt.status {
			t.Errorf("auth %+v: %d", tt, w.Code)
		}
	}
}
func TestCancelAndImageValidation(t *testing.T) {
	b := pngFixture(t)
	if e := validateImage(b, "png"); e != nil {
		t.Fatal(e)
	}
	for _, v := range [][]byte{[]byte("<html>not an image</html>"), b[:len(b)/2]} {
		if e := validateImage(v, "png"); e == nil {
			t.Fatal("accepted invalid image")
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
			w.Write(b)
		}
	}))
	defer srv.Close()
	s := Source{URL: srv.URL + "/{z}/{x}/{y}", Scheme: "xyz", Format: "png", Workers: 4}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(30 * time.Millisecond); cancel() }()
	r := fetch(ctx, s, Tile{4, 1, 2})
	if !errors.Is(r.Err, context.Canceled) {
		t.Fatal(r.Err)
	}
}
