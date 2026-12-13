package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Drive struct {
	Path, Label, FS string
	Free            uint64
	Removable       bool
	Total           uint64
}
type Tile struct {
	Z    int
	X, Y int64
}
type Job struct {
	ActualMin        int     `json:"actualMin,omitempty"`
	ActualMax        int     `json:"actualMax,omitempty"`
	ActualRange      bool    `json:"actualRange,omitempty"`
	ID               string  `json:"id"`
	Region           Feature `json:"region"`
	Source           Source  `json:"source"`
	Lo               int     `json:"lo"`
	Hi               int     `json:"hi"`
	Status           string  `json:"status"`
	Message          string  `json:"message"`
	Done             int64   `json:"done"`
	Failed           int64   `json:"failed"`
	Missing          int64   `json:"missing"`
	Estimate         float64 `json:"estimate"`
	Path             string  `json:"path"`
	Mode             string  `json:"mode"`
	Updated          string  `json:"updated"`
	RunKey           string  `json:"runKey"`
	DownloadSourceID string  `json:"downloadSourceId,omitempty"`
	provider         Source  `json:"-"`
	RetryTiles       []Tile  `json:"retryTiles,omitempty"`
	PartialAccepted  bool    `json:"partialAccepted,omitempty"`
}
type State struct {
	MapStyle   string    `json:"mapStyle,omitempty"`
	Library    string    `json:"library"`
	LibraryID  string    `json:"libraryId,omitempty"`
	Sources    []Source  `json:"sources"`
	Custom     []Feature `json:"custom"`
	Jobs       []*Job    `json:"jobs"`
	AutoResume bool      `json:"autoResume"`
	Dark       bool      `json:"dark"`
}
type App struct {
	metadata        metadataCache
	metadataBusy    bool
	mu              sync.Mutex
	requestMu       sync.Mutex
	libraryID       string
	migrating       bool
	importing       bool
	importRecovery  bool
	importCancel    context.CancelFunc
	importProgress  ImportProgress
	migrationPaused string
	moveCancel      context.CancelFunc
	moveProgress    MoveProgress
	state           State
	dir             string
	regions         []Feature
	cancel          context.CancelFunc
	active          string
	exporting       bool
	stopping        bool
	exportStatus    string
	exportProgress  ExportProgress
	exportStarted   time.Time
	exportCancel    context.CancelFunc
	token           string
	wake            chan struct{}
	closed          chan struct{}
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }
func atomicWrite(p string, b []byte) error {
	if e := os.MkdirAll(filepath.Dir(p), 0755); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(p), ".write-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	return replaceStateFile(f.Name(), p)
}
func (a *App) save() error {
	b, e := json.MarshalIndent(a.state, "", "  ")
	if e != nil {
		return e
	}
	return atomicWrite(filepath.Join(a.dir, "state.json"), b)
}
func newApp(dir string) (*App, error) {
	r, e := regions()
	if e != nil {
		return nil, e
	}
	a := &App{dir: dir, regions: r, wake: make(chan struct{}, 1), closed: make(chan struct{})}
	home, _ := os.UserHomeDir()
	a.state = State{Library: filepath.Join(home, "XTAK VEIL Maps"), AutoResume: true, Dark: true}
	b, e := os.ReadFile(filepath.Join(dir, "state.json"))
	fresh := os.IsNotExist(e)
	if e == nil {
		if e = json.Unmarshal(b, &a.state); e != nil {
			return nil, fmt.Errorf("invalid saved state: %w", e)
		}
	} else if !os.IsNotExist(e) {
		return nil, e
	} else {
		entries, _ := assets.ReadDir("sources")
		for _, v := range entries {
			raw, _ := assets.ReadFile("sources/" + v.Name())
			s, e := parseXML(raw)
			if e == nil {
				a.state.Sources = append(a.state.Sources, s)
			}
		}
	}
	if e = a.initLibrary(fresh); e != nil {
		return nil, e
	}
	if e = a.recoverImport(); e != nil {
		return nil, e
	}
	for _, j := range a.state.Jobs {
		if j.Status == "Downloading" || j.Status == "Queued" {
			if a.state.AutoResume {
				j.Status = "Queued"
			} else {
				j.Status = "Paused"
			}
			j.Message = "Recovered persisted job"
		}
	}
	if e = a.save(); e != nil {
		return nil, e
	}
	return a, nil
}
func (a *App) notify() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}
func (a *App) region(id string) (Feature, bool) {
	for _, f := range append(append([]Feature{}, a.regions...), a.state.Custom...) {
		if f.ID == id {
			return f, true
		}
	}
	return Feature{}, false
}
func (a *App) source(id string) (Source, bool) {
	for _, s := range a.state.Sources {
		if s.ID == id {
			return s, true
		}
	}
	return Source{}, false
}
func (a *App) job(id string) *Job {
	for _, j := range a.state.Jobs {
		if j.ID == id {
			return j
		}
	}
	return nil
}
func mapPath(root string, f Feature, s Source) string {
	return filepath.Join(root, safeName(f.Properties.Name), safeName(s.Name)+".mbtiles")
}
func (a *App) addJob(f Feature, s Source, lo, hi int, mode string) (*Job, error) {
	if !s.Allowed {
		return nil, fmt.Errorf("confirm offline download and redistribution permission for %s", s.Name)
	}
	if e := validZoom(lo, hi); e != nil {
		return nil, e
	}
	if lo < s.Min || hi > s.Max {
		return nil, fmt.Errorf("requested zoom outside declared source range %d–%d; edit source if authorized", s.Min, s.Max)
	}
	id := shortID(f.ID + ":" + s.ID)
	j := a.job(id)
	for _, other := range a.state.Jobs {
		if other.imported() && other.Region.ID == f.ID && other.DownloadSourceID == s.ID {
			if j != nil && j.ID != other.ID {
				return nil, fmt.Errorf("multiple maps match region/source; use Extend Zoom")
			}
			j = other
		}
	}
	if j != nil && j.imported() {
		return a.extendImported(j, s, lo, hi, mode)
	}
	if j != nil && (j.Status == "Downloading" || j.Status == "Queued") {
		return nil, fmt.Errorf("map already queued or active")
	}
	path := mapPath(a.state.Library, f, s)
	if j != nil {
		path = j.Path
	}
	for _, other := range a.state.Jobs {
		if other.ID != id && samePath(other.Path, path) {
			if other.imported() && other.Region.ID == f.ID {
				return nil, fmt.Errorf("matching imported map; use Extend Zoom in Map Library to confirm its source")
			}
			return nil, fmt.Errorf("name collision; rename map source or region")
		}
	}
	if j == nil {
		if _, e := os.Stat(path); e == nil {
			return nil, fmt.Errorf("existing untracked MBTiles; import or choose another name")
		}
	}
	if j == nil {
		j = &Job{ID: id, Path: path}
		a.state.Jobs = append(a.state.Jobs, j)
	}
	return a.queueJob(j, f, s, lo, hi, mode)
}
func (a *App) queueJob(j *Job, f Feature, s Source, lo, hi int, mode string) (*Job, error) {
	if mode != "refresh" {
		mode = "normal"
	}
	if j != nil && j.RunKey != "" && j.Lo == lo && j.Hi == hi && j.Mode == mode && (j.Status == "Paused" || j.Status == "Failed" || j.Status == "Incomplete") {
		j.Status = "Queued"
		j.RetryTiles = nil
		j.PartialAccepted = false
		if !j.imported() {
			j.Source = s
		}
		j.Message = "Resume"
		return j, nil
	}
	j.Region = f
	if !j.imported() {
		j.Source = s
	}
	j.Lo = lo
	j.Hi = hi
	j.Mode = mode
	j.RetryTiles = nil
	j.PartialAccepted = false
	j.RunKey = fmt.Sprint(time.Now().UnixNano())
	j.Status = "Queued"
	j.Message = ""
	j.Updated = now()
	j.Estimate = estimate(f, lo, hi)
	return j, nil
}
func (a *App) loop() {
	for {
		select {
		case <-a.closed:
			return
		case <-a.wake:
		case <-time.After(2 * time.Second):
		}
		for {
			a.mu.Lock()
			if a.active != "" && a.libraryError() != nil && a.cancel != nil {
				a.cancel()
			}
			if a.stopping || a.exporting || a.migrating || a.importing || a.importRecovery || a.metadataBusy || a.active != "" || a.libraryError() != nil {
				a.mu.Unlock()
				break
			}
			var j *Job
			for _, v := range a.state.Jobs {
				if v.Status == "Queued" {
					j = v
					break
				}
			}
			if j == nil {
				a.mu.Unlock()
				break
			}
			s, ok := a.source(j.providerID())
			if !ok || !s.Allowed || j.Lo < s.Min || j.Hi > s.Max {
				j.Status = "Paused"
				j.Message = "Source not currently authorized or zoom range changed"
				_ = a.save()
				a.mu.Unlock()
				continue
			} else if !j.imported() {
				j.Source = s
			}
			ctx, cancel := context.WithCancel(context.Background())
			a.cancel = cancel
			a.active = j.ID
			j.Status = "Downloading"
			j.Message = "Starting"
			copyJ := *j
			copyJ.provider = s
			_ = a.save()
			a.mu.Unlock()
			e := a.run(ctx, &copyJ)
			cancel()
			a.mu.Lock()
			j.Done = copyJ.Done
			j.Failed = copyJ.Failed
			j.Missing = copyJ.Missing
			if copyJ.ActualRange {
				j.ActualMin = copyJ.ActualMin
				j.ActualMax = copyJ.ActualMax
				j.ActualRange = true
			}
			j.Updated = now()
			if e == nil {
				j.RetryTiles = nil
				if j.Failed > 0 || j.Missing > 0 {
					j.Status = "Incomplete"
					j.Message = "Unresolved tiles remain; retry or accept partial export"
				} else {
					j.Status = "Complete"
					j.Message = "Verified database"
				}
			} else if errors.Is(e, context.Canceled) || errors.Is(e, errPause) {
				j.Status = "Paused"
				j.Message = e.Error()
				if errors.Is(e, errPause) {
					for _, other := range a.state.Jobs {
						if other.Status == "Queued" && other.providerID() == j.providerID() {
							other.Status = "Paused"
							other.Message = "Source paused: " + e.Error()
						}
					}
				}
			} else {
				j.Status = "Failed"
				j.Message = e.Error()
			}
			if a.migrationPaused == j.ID {
				if j.Status == "Paused" {
					j.Status = "Queued"
					j.Message = "Resuming after library move"
				}
				a.migrationPaused = ""
			}
			a.active = ""
			a.cancel = nil
			_ = a.save()
			a.mu.Unlock()
		}
	}
}
func (a *App) progress(j *Job) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.libraryError() != nil && a.cancel != nil {
		a.cancel()
	}
	if v := a.job(j.ID); v != nil {
		v.Done = j.Done
		v.Failed = j.Failed
		v.Missing = j.Missing
		v.Message = j.Message
		v.Updated = now()
	}
}

var errPause = errors.New("download paused")

type Result struct {
	Tile     Tile
	Data     []byte
	Kind     string
	Err      error
	Attempts int
}

var client = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{MaxIdleConns: 2 * maxWorkers, MaxIdleConnsPerHost: maxWorkers, MaxConnsPerHost: maxWorkers, IdleConnTimeout: 60 * time.Second, Proxy: http.ProxyFromEnvironment}}

func fetch(ctx context.Context, s Source, t Tile) Result {
	r := Result{Tile: t}
	for i := 0; i < 4; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				r.Err = ctx.Err()
				return r
			case <-time.After(time.Second * time.Duration(1<<(i-1))):
			}
		}
		req, e := http.NewRequestWithContext(ctx, "GET", s.tileURL(t.Z, t.X, t.Y), nil)
		if e != nil {
			r.Err = e
			return r
		}
		req.Header.Set("User-Agent", "XTAK-VEIL-Maps-Downloader/0.1.0 (authorized offline maps)")
		req.Header.Set("Accept", "image/png,image/jpeg,image/webp")
		r.Attempts++
		res, e := client.Do(req)
		if e != nil {
			if ctx.Err() != nil {
				r.Err = ctx.Err()
				return r
			}
			r.Err = fmt.Errorf("network request failed")
			if i == 3 {
				r.Err = fmt.Errorf("%w: network unavailable; resume when connected", errPause)
				return r
			}
			continue
		}
		code := res.StatusCode
		if code == 401 || code == 403 || code == 429 || code == 503 || (code >= 300 && code < 400) {
			retry := res.Header.Get("Retry-After")
			res.Body.Close()
			r.Err = fmt.Errorf("%w: HTTP %d; retry-after %s; resume after access/rate issue resolves", errPause, code, retry)
			return r
		}
		if code == 404 || code == 410 {
			res.Body.Close()
			r.Kind = "missing"
			r.Err = fmt.Errorf("HTTP %d", code)
			return r
		}
		if code != 200 {
			res.Body.Close()
			r.Err = fmt.Errorf("HTTP %d", code)
			continue
		}
		b, e := io.ReadAll(io.LimitReader(res.Body, 2*1024*1024+1))
		res.Body.Close()
		if e == nil && len(b) <= 2*1024*1024 {
			e = validateImage(b, s.Format)
		} else if e == nil {
			e = fmt.Errorf("tile exceeds 2 MiB")
		}
		if e != nil {
			r.Err = e
			continue
		}
		r.Data = b
		r.Kind = "ok"
		r.Err = nil
		return r
	}
	r.Kind = "failed"
	return r
}

// Keep concurrency bounded even if a saved profile was manually edited.
// The caller retains its existing 128-tile transaction/checkpoint batches.
func batchFetch(ctx context.Context, s Source, tiles []Tile) []Result {
	out := make([]Result, len(tiles))
	workers := s.Workers
	if workers < 1 {
		workers = defaultWorkers
	}
	if workers > maxWorkers {
		workers = maxWorkers
	}
	if workers > len(tiles) {
		workers = len(tiles)
	}
	if workers == 0 {
		return out
	}
	// Initialize results so cancellation never produces an apparently successful,
	// empty tile for work which was not dispatched.
	for i, t := range tiles {
		out[i] = Result{Tile: t, Err: context.Canceled}
	}
	jobs := make(chan int)
	var wg sync.WaitGroup
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := range jobs {
				if c.Err() != nil {
					return
				}
				out[n] = fetch(c, s, tiles[n])
				if errors.Is(out[n].Err, errPause) {
					cancel()
					return
				}
			}
		}()
	}
dispatch:
	for i := range tiles {
		select {
		case <-c.Done():
			break dispatch
		case jobs <- i:
		}
	}
	close(jobs)
	wg.Wait()
	return out
}
func schema(d *DB) error {
	e := d.exec(`PRAGMA journal_mode=DELETE; PRAGMA synchronous=FULL; CREATE TABLE IF NOT EXISTS metadata(name TEXT PRIMARY KEY,value TEXT); CREATE TABLE IF NOT EXISTS tiles(zoom_level INTEGER,tile_column INTEGER,tile_row INTEGER,tile_data BLOB); CREATE UNIQUE INDEX IF NOT EXISTS tile_index ON tiles(zoom_level,tile_column,tile_row); `)
	if e != nil {
		return e
	}
	return trackingSchema(d)
}
func trackingSchema(d *DB) error {
	return d.exec(`CREATE TABLE IF NOT EXISTS xtak_state(k TEXT PRIMARY KEY,v TEXT); CREATE TABLE IF NOT EXISTS xtak_fail(z INTEGER,x INTEGER,y INTEGER,kind TEXT,reason TEXT,PRIMARY KEY(z,x,y)); CREATE INDEX IF NOT EXISTS xtak_fail_order ON xtak_fail(z,y,x); CREATE TABLE IF NOT EXISTS xtak_fail_history(z INTEGER,x INTEGER,y INTEGER,attempts INTEGER,last_failure TEXT,PRIMARY KEY(z,x,y));`)
}
func put(d *DB, table, k, v string) error {
	if table == "metadata" {
		return d.exec("UPDATE metadata SET value=" + q(v) + " WHERE name=" + q(k) + "; INSERT INTO metadata(name,value) SELECT " + q(k) + "," + q(v) + " WHERE NOT EXISTS(SELECT 1 FROM metadata WHERE name=" + q(k) + ")")
	}
	return d.exec("INSERT OR REPLACE INTO xtak_state VALUES(" + q(k) + "," + q(v) + ")")
}
func get(d *DB, k string) string {
	v, _ := d.scalar("SELECT v FROM xtak_state WHERE k=" + q(k))
	return v
}
func cursor(d *DB) Tile { var t Tile; _ = json.Unmarshal([]byte(get(d, "cursor")), &t); return t }
func (a *App) run(ctx context.Context, j *Job) error {
	a.mu.Lock()
	available := a.libraryError()
	a.mu.Unlock()
	if available != nil {
		return available
	}
	if _, e := os.Stat(j.Path); os.IsNotExist(e) && (j.Done > 0 || j.Failed > 0 || j.Missing > 0 || j.imported()) {
		return fmt.Errorf("registered database missing; refusing to recreate %s", j.Path)
	}
	if e := os.MkdirAll(filepath.Dir(j.Path), 0755); e != nil {
		return e
	}
	provider := j.Source
	if j.provider.ID != "" {
		provider = j.provider
	}
	scheme := "tms"
	b := bounds(j.Region)
	if j.imported() {
		if provider.ID != j.DownloadSourceID || !provider.Allowed {
			return fmt.Errorf("imported map requires an authorized associated provider")
		}
		if _, e := os.Stat(j.Path); e != nil {
			return e
		}
		for _, suffix := range []string{"-wal", "-journal"} {
			if _, e := os.Stat(j.Path + suffix); e == nil {
				return fmt.Errorf("database has active working files; close other applications first")
			}
		}
	}
	d, e := openDB(j.Path, false)
	if e != nil {
		return e
	}
	defer d.close()
	if e = d.exec("PRAGMA trusted_schema=OFF"); e != nil {
		return e
	}
	if j.imported() {
		oldBounds, err := checkImported(d, j, provider)
		if err != nil {
			return err
		}
		scheme = j.Source.Scheme
		b = unionBounds(b, oldBounds)
		// Ensure unique coordinate storage, including legacy tables without a unique index.
		if e = ensureTileIndex(d); e != nil {
			return e
		}
		// Imported progress is not valid for a new owner/provider. Preserve tiles and metadata.
		owner := j.ID + ":" + provider.ID
		if get(d, "r6_import_owner") != owner {
			if e = d.tx(func() error {
				return d.exec("DROP TABLE IF EXISTS xtak_state; DROP TABLE IF EXISTS xtak_fail; DROP TABLE IF EXISTS xtak_fail_history")
			}); e != nil {
				return e
			}
			if e = trackingSchema(d); e != nil {
				return e
			}
			if e = put(d, "xtak_state", "r6_import_owner", owner); e != nil {
				return e
			}
		}
	}
	if j.imported() {
		e = d.exec("PRAGMA journal_mode=DELETE; PRAGMA synchronous=FULL")
		if e == nil {
			e = trackingSchema(d)
		}
	} else {
		e = schema(d)
	}
	if e != nil {
		return e
	}
	defer func() {
		_ = updateZoomMetadata(d)
		{
			if rows, err := d.query("SELECT min(zoom_level),max(zoom_level) FROM tiles"); err == nil && len(rows) > 0 && rows[0][0] != "" {
				j.ActualRange = true
				j.ActualMin, _ = strconv.Atoi(rows[0][0])
				j.ActualMax, _ = strconv.Atoi(rows[0][1])
			}
		}
	}()
	if j.ActualRange {
		if v, err := d.scalar("SELECT value FROM metadata WHERE name='bounds' LIMIT 1"); err == nil {
			if prior, ok := parseBounds(v); ok {
				b = unionBounds(b, prior)
			}
		}
	}
	sig := fmt.Sprintf("%s/%d/%d/%s", j.ID, j.Lo, j.Hi, j.Mode)
	if j.Mode == "refresh" || j.imported() {
		sig += "/" + j.RunKey
	}
	if j.imported() {
		sig += "/r6/" + provider.ID + "/" + scheme
	}
	old := get(d, "signature")
	if old != sig {
		if e = d.tx(func() error {
			if e := put(d, "xtak_state", "signature", sig); e != nil {
				return e
			}
			if e := put(d, "xtak_state", "cursor", fmt.Sprintf(`{"Z":%d,"X":0,"Y":0}`, j.Lo)); e != nil {
				return e
			}
			return put(d, "xtak_state", "scanned", "no")
		}); e != nil {
			return e
		}
	}
	if e = d.tx(func() error {
		if j.imported() {
			return put(d, "metadata", "bounds", fmt.Sprintf("%f,%f,%f,%f", b[0], b[1], b[2], b[3]))
		}
		for k, v := range map[string]string{"name": j.Source.Name, "type": "baselayer", "version": "1.3", "format": j.Source.Format, "scheme": "tms", "bounds": fmt.Sprintf("%f,%f,%f,%f", b[0], b[1], b[2], b[3]), "attribution": j.Source.Attribution, "description": j.Region.Properties.Name, "xtak_source_id": j.Source.ID, "xtak_region_id": j.Region.ID} {
			if e := put(d, "metadata", k, v); e != nil {
				return e
			}
		}
		return nil
	}); e != nil {
		return e
	}
	update := func() error {
		for sql, target := range map[string]*int64{"SELECT count(*) FROM tiles": &j.Done, "SELECT count(*) FROM xtak_fail WHERE kind='failed'": &j.Failed, "SELECT count(*) FROM xtak_fail WHERE kind='missing'": &j.Missing} {
			v, e := d.scalar(sql)
			if e != nil {
				return e
			}
			*target, _ = strconv.ParseInt(v, 10, 64)
		}
		a.progress(j)
		return nil
	}
	if e = update(); e != nil {
		return e
	}
	lastUpdate := time.Now()
	commit := func(ts []Tile, next *Tile, force bool) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if freeSpace(filepath.Dir(j.Path)) < 4*1024*1024 {
			return fmt.Errorf("insufficient disk space")
		}
		todo := []Tile{}
		wasStored := map[Tile]bool{}
		for _, t := range ts {
			{
				stored, e := d.scalar(fmt.Sprintf("SELECT 1 FROM tiles WHERE zoom_level=%d AND tile_column=%d AND tile_row=%d LIMIT 1", t.Z, t.X, storedRow(scheme, t)))
				if e != nil {
					return e
				}
				if stored == "1" {
					wasStored[t] = true
					if !force {
						continue
					}
				}
			}
			todo = append(todo, t)
		}
		results := batchFetch(ctx, provider, todo)
		for _, r := range results {
			if errors.Is(r.Err, errPause) {
				return r.Err
			}
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		deltaDone, deltaFailed, deltaMissing := int64(0), int64(0), int64(0)
		e := d.tx(func() error {
			for _, r := range results {
				t := r.Tile
				where := fmt.Sprintf("z=%d AND x=%d AND y=%d", t.Z, t.X, t.Y)
				prior, er := d.scalar("SELECT kind FROM xtak_fail WHERE " + where)
				if er != nil {
					return er
				}
				if prior == "missing" {
					deltaMissing--
				} else if prior == "failed" {
					deltaFailed--
				}
				if r.Err == nil {
					if !wasStored[t] {
						deltaDone++
					}
					if e := d.tile(t.Z, t.X, storedRow(scheme, t), r.Data); e != nil {
						return e
					}
					if e := d.exec("DELETE FROM xtak_fail_history WHERE " + where); e != nil {
						return e
					}
					if e := d.exec("DELETE FROM xtak_fail WHERE " + where); e != nil {
						return e
					}
				} else {
					kind := r.Kind
					if kind != "missing" {
						kind = "failed"
						deltaFailed++
					} else {
						deltaMissing++
					}
					if e := d.exec(fmt.Sprintf("INSERT INTO xtak_fail_history VALUES(%d,%d,%d,%d,%s) ON CONFLICT(z,x,y) DO UPDATE SET attempts=attempts+excluded.attempts,last_failure=excluded.last_failure", t.Z, t.X, t.Y, r.Attempts, q(now()))); e != nil {
						return e
					}
					if e := d.exec(fmt.Sprintf("INSERT OR REPLACE INTO xtak_fail VALUES(%d,%d,%d,%s,%s)", t.Z, t.X, t.Y, q(kind), q(r.Err.Error()))); e != nil {
						return e
					}
				}
			}
			if next != nil {
				b, _ := json.Marshal(next)
				return put(d, "xtak_state", "cursor", string(b))
			}
			return nil
		})
		if e != nil {
			return e
		}
		j.Done += deltaDone
		j.Failed += deltaFailed
		j.Missing += deltaMissing
		if time.Since(lastUpdate) > 2*time.Second {
			j.Message = "Downloading and committing tiles"
			a.progress(j)
			lastUpdate = time.Now()
		}
		return nil
	}
	if get(d, "scanned") != "yes" {
		cur := cursor(d)
		if cur.Z < j.Lo {
			cur.Z = j.Lo
		}
		for z := cur.Z; z <= j.Hi; z++ {
			start := int64(0)
			if z == cur.Z {
				start = cur.Y
			}
			e = spans(ctx, j.Region, z, start, func(y, lo, hi int64) error {
				if z == cur.Z && y == cur.Y && lo < cur.X {
					lo = cur.X
				}
				for x := lo; x <= hi; {
					end := x + 127
					if end > hi {
						end = hi
					}
					ts := make([]Tile, 0, end-x+1)
					for k := x; k <= end; k++ {
						ts = append(ts, Tile{z, k, y})
					}
					next := Tile{z, end + 1, y}
					if e := commit(ts, &next, j.Mode == "refresh"); e != nil {
						return e
					}
					x = end + 1
				}
				return nil
			})
			if e != nil {
				_ = update()
				return e
			}
			if e = put(d, "xtak_state", "cursor", fmt.Sprintf(`{"Z":%d,"X":0,"Y":0}`, z+1)); e != nil {
				return e
			}
		}
		if e = put(d, "xtak_state", "scanned", "yes"); e != nil {
			return e
		}
	} else if len(j.RetryTiles) > 0 {
		for _, t := range j.RetryTiles {
			exists, err := d.scalar("SELECT 1 FROM xtak_fail WHERE " + tileWhere(t))
			if err != nil {
				return err
			}
			if exists != "1" {
				continue
			}
			if e = commit([]Tile{t}, nil, true); e != nil {
				_ = update()
				return e
			}
		}
	} else { // bounded retry pass: cursor by coordinate, do not loop indefinitely on failures
		var prev Tile
		prev.Z = -1
		for {
			scope := ""
			if j.imported() {
				scope = fmt.Sprintf(" AND z BETWEEN %d AND %d", j.Lo, j.Hi)
			}
			rows, e := d.query(fmt.Sprintf("SELECT z,x,y FROM xtak_fail WHERE (z>%d OR (z=%d AND (y>%d OR (y=%d AND x>%d))))%s ORDER BY z,y,x LIMIT 128", prev.Z, prev.Z, prev.Y, prev.Y, prev.X, scope))
			if e != nil {
				return e
			}
			if len(rows) == 0 {
				break
			}
			ts := []Tile{}
			for _, r := range rows {
				z, _ := strconv.Atoi(r[0])
				x, _ := strconv.ParseInt(r[1], 10, 64)
				y, _ := strconv.ParseInt(r[2], 10, 64)
				prev = Tile{z, x, y}
				ts = append(ts, prev)
			}
			if e = commit(ts, nil, true); e != nil {
				_ = update()
				return e
			}
		}
	}
	if e = update(); e != nil {
		return e
	}
	return finalize(d)
}
func updateZoomMetadata(d *DB) error {
	rows, e := d.query("SELECT min(zoom_level),max(zoom_level) FROM tiles")
	if e != nil {
		return e
	}
	if len(rows) > 0 && rows[0][0] != "" {
		if e = put(d, "metadata", "minzoom", rows[0][0]); e != nil {
			return e
		}
		if e = put(d, "metadata", "maxzoom", rows[0][1]); e != nil {
			return e
		}
	}
	return nil
}
func finalize(d *DB) error {
	if e := updateZoomMetadata(d); e != nil {
		return e
	}
	v, e := d.scalar("PRAGMA quick_check")
	if e != nil {
		return e
	}
	if v != "ok" {
		return fmt.Errorf("database integrity check: %s", v)
	}
	return nil
}
func validCustom(name string, points []Point) (Feature, error) {
	var f Feature
	name = strings.TrimSpace(name)
	if name == "" || safeName(name) != name {
		return f, fmt.Errorf("enter safe region name")
	}
	if len(points) < 3 || len(points) > 10000 {
		return f, fmt.Errorf("polygon needs 3–10000 points")
	}
	for _, p := range points {
		if math.IsNaN(p[0]) || math.IsNaN(p[1]) || p[0] < -180 || p[0] > 180 || p[1] < -85.05112878 || p[1] > 85.05112878 {
			return f, fmt.Errorf("invalid coordinates")
		}
	}
	if points[0] != points[len(points)-1] {
		points = append(points, points[0])
	}
	for i := 1; i < len(points); i++ {
		if math.Abs(points[i][0]-points[i-1][0]) > 180 {
			return f, fmt.Errorf("split custom antimeridian polygons into separate regions")
		}
	}
	f.Properties.Name = name
	f.Geometry.Type = "MultiPolygon"
	f.Geometry.Coordinates = [][][]Point{{points}}
	b, _ := json.Marshal(points)
	f.ID = "custom-" + shortID(name+string(b))
	return f, nil
}
func sortJobs(j []*Job) { sort.Slice(j, func(i, k int) bool { return j[i].Path < j[k].Path }) }
