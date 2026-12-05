package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The selected provider is an assertion of imagery identity, not proof that
// two independently produced raster maps show the same imagery.
type ImportRequest struct {
	Path, Region, Name, Scheme, SourceID, Action string
	Confirm, ReplaceConfirm                      bool
}
type ImportSummary struct {
	Path     string `json:"path"`
	Name     string `json:"name"`
	Format   string `json:"format"`
	Scheme   string `json:"scheme"`
	Min      int    `json:"min"`
	Max      int    `json:"max"`
	Tiles    int64  `json:"tiles"`
	Size     int64  `json:"size"`
	Provider string `json:"provider,omitempty"`
}
type ImportPlan struct {
	Incoming      ImportSummary  `json:"incoming"`
	Existing      *ImportSummary `json:"existing,omitempty"`
	Registered    bool           `json:"registered"`
	CanMerge      bool           `json:"canMerge"`
	CanReplace    bool           `json:"canReplace"`
	Identical     bool           `json:"identical"`
	Reason        string         `json:"reason,omitempty"`
	Required      uint64         `json:"required"`
	Free          uint64         `json:"free"`
	Compared      bool           `json:"compared"`
	Missing       int64          `json:"missing"`
	Duplicates    int64          `json:"duplicates"`
	MissingBytes  int64          `json:"missingBytes"`
	MergeRequired uint64         `json:"mergeRequired"`
}
type ImportProgress struct {
	Phase      string  `json:"phase"`
	Message    string  `json:"message"`
	Total      int64   `json:"total"`
	Processed  int64   `json:"processed"`
	Added      int64   `json:"added"`
	Duplicates int64   `json:"duplicates"`
	Copied     int64   `json:"copied"`
	CopyTotal  int64   `json:"copyTotal"`
	Bytes      int64   `json:"bytes"`
	Zoom       int     `json:"zoom"`
	Elapsed    float64 `json:"elapsed"`
	Rate       float64 `json:"rate"`
	ETA        float64 `json:"eta"`
	CanCancel  bool    `json:"canCancel"`
}
type importJournal struct {
	LibraryID, OldHash, NewHash, Stage string
	Job                                Job
}
type importSpec struct {
	plan                 ImportPlan
	incoming, target     Job
	existing             bool
	oldHash, newHash     string
	oldBounds, newBounds [4]float64
	action               string
}

func summary(j Job, m MapRecord) ImportSummary {
	return ImportSummary{j.Path, j.Source.Name, cleanFormat(m.Format), j.Source.Scheme, m.Min, m.Max, m.Tiles, m.Size, j.providerID()}
}
func inspectMerge(ctx context.Context, j Job, scheme string, explicit bool, preview ...bool) (MapRecord, [4]float64, error) {
	var b [4]float64
	if e := cleanExisting(j.Path); e != nil {
		return MapRecord{}, b, e
	}
	if st, e := os.Stat(j.Path); e != nil || !st.Mode().IsRegular() {
		return MapRecord{}, b, fmt.Errorf("select a regular MBTiles file")
	}
	if e := noSidecars(j.Path); e != nil {
		return MapRecord{}, b, e
	}
	light := len(preview) > 0 && preview[0]
	m, e := inspectMode(j, &exportTracker{ctx: ctx, start: time.Now()}, !light)
	if e != nil {
		return m, b, e
	}
	d, e := openDB(j.Path, true)
	if e != nil {
		return m, b, e
	}
	defer d.close()
	if e = d.exec("PRAGMA trusted_schema=OFF; PRAGMA query_only=ON"); e != nil {
		return m, b, e
	}
	declared, e := d.scalar("SELECT lower(trim(value)) FROM metadata WHERE name='scheme' LIMIT 1")
	if e != nil {
		return m, b, e
	}
	if scheme == "" {
		scheme = declared
		if scheme == "" {
			scheme = "tms"
		}
	}
	if declared != "" && declared != scheme {
		return m, b, fmt.Errorf("selected row scheme disagrees with database metadata")
	}
	if scheme != "tms" && scheme != "xyz" {
		return m, b, fmt.Errorf("choose XYZ or TMS row scheme")
	}
	j.Source.Scheme = scheme
	j.Source.Format = cleanFormat(m.Format)
	m.Scheme = scheme
	b, e = checkImportedLayout(d, &j, Source{Format: j.Source.Format}, explicit || declared == "", light)
	return m, b, e
}

// Called with state stable (request serialization + either no active download or import gate).
func (a *App) importSpec(p ImportRequest, contexts ...context.Context) (s importSpec, e error) {
	ctx := context.Background()
	if len(contexts) > 0 {
		ctx = contexts[0]
	}
	return a.importSpecMode(p, ctx, false)
}

func (a *App) importSpecMode(p ImportRequest, ctx context.Context, light bool) (s importSpec, e error) {
	f, ok := a.region(p.Region)
	if !ok {
		return s, fmt.Errorf("unknown region")
	}
	if !filepath.IsAbs(p.Path) || !strings.EqualFold(filepath.Ext(p.Path), ".mbtiles") {
		return s, fmt.Errorf("select an absolute .mbtiles file path")
	}
	if p.Scheme != "tms" && p.Scheme != "xyz" {
		return s, fmt.Errorf("choose stored row scheme")
	}
	name := p.Name
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(p.Path), filepath.Ext(p.Path))
	}
	if name == "" || safeName(name) != name {
		return s, fmt.Errorf("invalid map name")
	}
	src := Source{ID: "import-" + shortID(name+p.Path), Name: name, Scheme: p.Scheme}
	s.incoming = Job{ID: shortID(f.ID + src.ID), Region: f, Source: src, Path: p.Path, Status: "Complete", Updated: now()}
	m, b, e := inspectMerge(ctx, s.incoming, p.Scheme, true, light)
	if e != nil {
		return s, e
	}
	s.newBounds = b
	s.newHash = m.SHA
	s.incoming.Source.Format = cleanFormat(m.Format)
	s.incoming.Lo = m.Min
	s.incoming.Hi = m.Max
	s.incoming.Done = m.Tiles
	s.incoming.Estimate = float64(m.Tiles)
	s.plan.Incoming = summary(s.incoming, m)
	if p.SourceID != "" {
		v, ok := a.source(p.SourceID)
		if !ok || !v.Allowed || v.Format != s.incoming.Source.Format {
			return s, fmt.Errorf("select compatible authorized provider")
		}
		s.incoming.DownloadSourceID = v.ID
		s.plan.Incoming.Provider = v.ID
	}
	s.target = s.incoming
	s.target.Path = mapPath(a.state.Library, f, src)
	if _, e = relativeInside(a.state.Library, s.target.Path); e != nil {
		return s, e
	}
	parent := filepath.Dir(s.target.Path)
	if _, e = os.Stat(parent); e == nil {
		if e = cleanExisting(parent); e != nil {
			return s, e
		}
	} else if !os.IsNotExist(e) {
		return s, e
	}
	for _, j := range a.state.Jobs {
		if samePath(j.Path, s.target.Path) {
			if s.plan.Registered {
				return s, fmt.Errorf("ambiguous registered destination")
			}
			s.target = *j
			s.plan.Registered = true
		}
	}
	st, e := os.Lstat(s.target.Path)
	if e != nil && !os.IsNotExist(e) {
		return s, e
	}
	s.existing = e == nil
	if !s.existing && s.plan.Registered {
		return s, fmt.Errorf("registered destination missing; restore it before importing")
	}
	if s.existing {
		if !st.Mode().IsRegular() {
			return s, fmt.Errorf("destination is not a regular file")
		}
		if e = cleanExisting(s.target.Path); e != nil {
			return s, e
		}
		orig := s.target
		stored := ""
		if s.plan.Registered && orig.imported() {
			stored = orig.Source.Scheme
		}
		om, ob, err := inspectMerge(ctx, orig, stored, false, light)
		if err != nil {
			return s, fmt.Errorf("existing map: %w", err)
		}
		orig.Source.Scheme = om.Scheme
		orig.Source.Format = cleanFormat(om.Format)
		s.oldBounds = ob
		s.oldHash = om.SHA
		v := summary(orig, om)
		s.plan.Existing = &v
		s.plan.Identical = m.SHA != "" && m.SHA == om.SHA
		s.plan.CanMerge = cleanFormat(m.Format) == cleanFormat(om.Format)
		s.plan.CanReplace = s.plan.CanMerge && m.Scheme == om.Scheme
		if s.plan.Registered && s.target.Region.ID != f.ID {
			s.plan.CanMerge = false
			s.plan.CanReplace = false
			s.plan.Reason = "existing map belongs to a different region"
		}
		if s.plan.Registered && p.SourceID != "" && s.target.providerID() != "" && s.target.providerID() != p.SourceID {
			s.plan.CanMerge = false
			s.plan.CanReplace = false
			s.plan.Reason = "selected provider differs from registered source"
		}
		if !s.plan.CanMerge && s.plan.Reason == "" {
			s.plan.Reason = "raster formats differ"
		}
		if !s.plan.Registered {
			s.target = orig
			s.target.Source.ID = src.ID
			s.target.Source.Name = name
			s.target.DownloadSourceID = s.incoming.DownloadSourceID
			s.target.ID = s.incoming.ID
			s.target.Region = f
			s.target.Status = "Complete"
		}
		// preserve the existing provider/source identity even if its online row scheme differs
		if s.target.imported() {
			s.target.Source.Scheme = om.Scheme
			s.target.Source.Format = cleanFormat(om.Format)
		} else if om.Scheme != "tms" {
			s.plan.CanMerge = false
			s.plan.CanReplace = false
			s.plan.Reason = "downloaded map must retain TMS storage"
		}
	}
	// Disallow association duplicates for new or newly registered imports.
	if !s.plan.Registered {
		for _, j := range a.state.Jobs {
			if j.ID == s.target.ID {
				return s, fmt.Errorf("duplicate map identity")
			}
			if s.target.providerID() != "" && j.Region.ID == f.ID && j.providerID() == s.target.providerID() {
				return s, fmt.Errorf("another registered map uses the selected provider; choose Associate later")
			}
		}
	}
	size := uint64(m.Size)
	if s.existing {
		size += uint64(st.Size())
	}
	s.plan.Required = size + size/4 + 32*1024*1024
	s.plan.Free = freeSpace(a.state.Library)
	s.plan.MergeRequired = s.plan.Required
	if light && s.plan.Registered && s.plan.CanMerge {
		missing, payload, compared, err := compareCoordinates(ctx, s.target.Path, s.incoming.Path, s.plan.Existing.Scheme, s.plan.Incoming.Scheme, s.plan.Incoming.Tiles)
		if err != nil {
			return s, err
		}
		if compared {
			s.plan.Compared = true
			s.plan.Missing = missing
			s.plan.Duplicates = s.plan.Incoming.Tiles - missing
			s.plan.MissingBytes = payload
			if missing == 0 {
				s.plan.MergeRequired = 0
			}
		}
	}
	if fat32(s.target.Path) && size >= 1<<32 {
		s.plan.Reason = "possible merged database exceeds FAT32 file size limit"
		if !s.plan.Compared || s.plan.Missing != 0 {
			s.plan.CanMerge = false
		}
		s.plan.CanReplace = false
	}
	s.action = p.Action
	return s, nil
}
func (a *App) startImport(p ImportRequest) error {
	// Lock held by caller. Queue loop is blocked before the worker starts.
	if a.active != "" || a.exporting || a.migrating || a.importing {
		return fmt.Errorf("pause active downloads and exports before importing")
	}
	if p.Action == "" {
		p.Action = "import"
	}
	if p.Action != "import" && p.Action != "merge" && p.Action != "replace" && p.Action != "register" {
		return fmt.Errorf("invalid import action")
	}
	if p.SourceID != "" && !p.Confirm {
		return fmt.Errorf("confirm source compatibility")
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.importing = true
	a.importCancel = cancel
	a.importProgress = ImportProgress{Phase: "Inspecting", CanCancel: true, ETA: -1}
	go func() {
		start := time.Now()
		progress := ImportProgress{Phase: "Inspecting", CanCancel: true, ETA: -1}
		emit := func() {
			progress.Elapsed = time.Since(start).Seconds()
			a.mu.Lock()
			if ctx.Err() != nil {
				progress.CanCancel = false
			}
			a.importProgress = progress
			a.mu.Unlock()
		}
		// State is frozen by the import gate; read under lock only for quick snapshots.
		e := a.executeImport(ctx, p, &progress, emit)
		a.mu.Lock()
		a.importing = false
		a.importCancel = nil
		progress.CanCancel = false
		progress.ETA = -1
		progress.Elapsed = time.Since(start).Seconds()
		if e != nil {
			if ctx.Err() != nil && progress.Phase != "Publishing" {
				progress.Phase = "Cancelled"
			} else {
				progress.Phase = "Failed"
			}
			progress.Message = e.Error()
		} else {
			progress.Phase = "Complete"
			if progress.Message == "" {
				progress.Message = "Map imported"
			}
		}
		a.importProgress = progress
		a.mu.Unlock()
		cancel()
		a.notify()
	}()
	return nil
}
func contextCopy(ctx context.Context, w io.Writer, r io.Reader, tick func(int64)) (int64, error) {
	buf := make([]byte, 1024*1024)
	var n int64
	for {
		if e := ctx.Err(); e != nil {
			return n, e
		}
		k, e := r.Read(buf)
		if k > 0 {
			m, er := w.Write(buf[:k])
			n += int64(m)
			if er != nil {
				return n, er
			}
			if m != k {
				return n, io.ErrShortWrite
			}
			if tick != nil {
				tick(n)
			}
		}
		if e == io.EOF {
			return n, nil
		}
		if e != nil {
			return n, e
		}
	}
}
func stageImportCopy(ctx context.Context, src, dst, expected string, p *ImportProgress, emit func()) error {
	r, e := os.Open(src)
	if e != nil {
		return e
	}
	defer r.Close()
	f, e := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	h := sha256.New()
	p.Phase = "Copying"
	st, e := r.Stat()
	if e != nil {
		f.Close()
		return e
	}
	p.CopyTotal = st.Size()
	emit()
	start := time.Now()
	last := start
	n, e := contextCopy(ctx, io.MultiWriter(f, h), r, func(n int64) {
		p.Copied = n
		if time.Since(last) > 150*time.Millisecond {
			p.Rate = float64(n) / time.Since(start).Seconds()
			if p.Rate > 0 {
				p.ETA = float64(p.CopyTotal-n) / p.Rate
			}
			emit()
			last = time.Now()
		}
	})
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	if n != p.CopyTotal || fmt.Sprintf("%x", h.Sum(nil)) != expected {
		return fmt.Errorf("source changed during copy")
	}
	p.Phase = "Verifying copy"
	p.Copied = n
	emit()
	v, e := os.Open(dst)
	if e != nil {
		return e
	}
	defer v.Close()
	h.Reset()
	n, e = contextCopy(ctx, h, v, nil)
	if e != nil {
		return e
	}
	if n != p.CopyTotal || fmt.Sprintf("%x", h.Sum(nil)) != expected {
		return fmt.Errorf("staging checksum mismatch")
	}
	return nil
}
func readonlyURI(path string) string {
	p := filepath.ToSlash(path)
	if len(p) > 1 && p[1] == ':' {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p, RawQuery: "mode=ro"}).String()
}
func tablePresent(d *DB, name string) (bool, error) {
	v, e := d.scalar("SELECT 1 FROM main.sqlite_master WHERE type='table' AND name=" + q(name))
	return v == "1", e
}
func countSQL(d *DB, sql string) (int64, error) {
	v, e := d.scalar(sql)
	if e != nil {
		return 0, e
	}
	return strconv.ParseInt(v, 10, 64)
}
func mergeTiles(ctx context.Context, d *DB, incoming, old, fromScheme, toScheme string, oldCount int64, p *ImportProgress, emit func()) error {
	if e := d.exec("ATTACH DATABASE " + q(readonlyURI(incoming)) + " AS incoming"); e != nil {
		return e
	}
	defer d.exec("DETACH DATABASE incoming")
	if e := d.exec("ATTACH DATABASE " + q(readonlyURI(old)) + " AS original"); e != nil {
		return e
	}
	defer d.exec("DETACH DATABASE original")
	if e := ensureTileIndex(d); e != nil {
		return e
	}
	row := "i.tile_row"
	if fromScheme != toScheme {
		row = "((1 << i.zoom_level)-1-i.tile_row)"
	}
	key := "(i.zoom_level,i.tile_column,i.tile_row)"
	last := "(-1,-1,-1)"
	cols := "i.zoom_level,i.tile_column,i.tile_row"
	order := cols
	rowid := false
	if _, er := d.query("SELECT rowid FROM incoming.tiles LIMIT 1"); er == nil {
		rowid = true
		key = "i.rowid"
		last = "(-9223372036854775807-1)"
		cols += ",i.rowid"
		order = "i.rowid"
	}
	p.Phase = "Merging"
	start := time.Now()
	emit()
	for {
		if e := ctx.Err(); e != nil {
			return e
		}
		lower := key + ">" + last
		if p.Processed == 0 {
			lower = "1"
		}
		rs, e := d.query("SELECT " + cols + " FROM incoming.tiles i WHERE " + lower + " ORDER BY " + order + " LIMIT 2048")
		if e != nil {
			return e
		}
		if len(rs) == 0 {
			break
		}
		r := rs[len(rs)-1]
		end := "(" + strings.Join(r, ",") + ")"
		if rowid {
			end = r[3]
		}
		where := lower + " AND " + key + "<=" + end
		join := "t.zoom_level=i.zoom_level AND t.tile_column=i.tile_column AND t.tile_row=" + row
		var n, nb int64
		e = d.tx(func() error {
			var er error
			stats, er := d.query("SELECT count(*),coalesce(sum(length(i.tile_data)),0) FROM incoming.tiles i WHERE " + where + " AND NOT EXISTS(SELECT 1 FROM main.tiles t WHERE " + join + ")")
			if er != nil {
				return er
			}
			if len(stats) != 1 || len(stats[0]) != 2 {
				return fmt.Errorf("missing merge statistics")
			}
			n, er = strconv.ParseInt(stats[0][0], 10, 64)
			if er != nil {
				return er
			}
			nb, er = strconv.ParseInt(stats[0][1], 10, 64)
			if er != nil {
				return er
			}
			if er = d.exec("INSERT INTO main.tiles(zoom_level,tile_column,tile_row,tile_data) SELECT i.zoom_level,i.tile_column," + row + ",i.tile_data FROM incoming.tiles i WHERE " + where + " AND NOT EXISTS(SELECT 1 FROM main.tiles t WHERE " + join + ")"); er != nil {
				return er
			}
			actual, er := countSQL(d, "SELECT changes()")
			if er != nil {
				return er
			}
			if actual != n {
				return fmt.Errorf("unexpected tile insertion count")
			}
			return nil
		})
		if e != nil {
			return e
		}
		p.Processed += int64(len(rs))
		p.Added += n
		p.Duplicates += int64(len(rs)) - n
		p.Bytes += nb
		p.Zoom, _ = strconv.Atoi(r[0])
		dt := time.Since(start).Seconds()
		p.Rate = float64(p.Bytes) / dt
		if p.Processed > 0 {
			p.ETA = float64(p.Total-p.Processed) * dt / float64(p.Processed)
		}
		emit()
		last = end
	}
	if p.Processed != p.Total {
		return fmt.Errorf("incoming tile count changed")
	}
	p.Phase = "Verifying tiles"
	emit()
	n, e := countSQL(d, "SELECT count(*) FROM main.tiles")
	if e != nil {
		return e
	}
	if n != oldCount+p.Added {
		return fmt.Errorf("merged count mismatch")
	}
	// Full byte comparison, not just a sample, for every original coordinate.
	v, e := d.scalar("SELECT 1 FROM original.tiles o LEFT JOIN main.tiles t ON t.zoom_level=o.zoom_level AND t.tile_column=o.tile_column AND t.tile_row=o.tile_row WHERE t.tile_data IS NULL OR t.tile_data != o.tile_data LIMIT 1")
	if e != nil {
		return e
	}
	if v != "" {
		return fmt.Errorf("existing tile preservation verification failed")
	}
	// Clear only genuinely resolved coordinates, not a failed refresh of a tile already present before merge.
	rowF := "f.y"
	if toScheme == "tms" {
		rowF = "((1 << f.z)-1-f.y)"
	}
	for _, table := range []string{"xtak_fail", "xtak_fail_history"} {
		present, e := tablePresent(d, table)
		if e != nil {
			return e
		}
		if !present {
			continue
		}
		match := "t.zoom_level=f.z AND t.tile_column=f.x AND t.tile_row=" + rowF
		if e = d.exec("DELETE FROM main." + table + " AS f WHERE EXISTS(SELECT 1 FROM main.tiles t WHERE " + match + ") AND NOT EXISTS(SELECT 1 FROM original.tiles t WHERE " + match + ")"); e != nil {
			return e
		}
	}
	return ctx.Err()
}
func reconcileImport(d *DB, j *Job, b [4]float64, scheme string, replace bool) error {
	if e := d.exec("PRAGMA trusted_schema=OFF; PRAGMA journal_mode=DELETE; PRAGMA synchronous=FULL"); e != nil {
		return e
	}
	if e := ensureTileIndex(d); e != nil {
		return e
	}
	if j.imported() && (j.DownloadSourceID == "" || get(d, "r6_import_owner") != j.ID+":"+j.DownloadSourceID) {
		replace = true
	}
	if replace {
		if e := d.exec("DROP TABLE IF EXISTS xtak_state; DROP TABLE IF EXISTS xtak_fail; DROP TABLE IF EXISTS xtak_fail_history"); e != nil {
			return e
		}
	}
	if e := trackingSchema(d); e != nil {
		return e
	}
	if j.imported() && j.DownloadSourceID != "" {
		if e := put(d, "xtak_state", "r6_import_owner", j.ID+":"+j.DownloadSourceID); e != nil {
			return e
		}
	}
	if e := d.tx(func() error {
		for k, v := range map[string]string{"scheme": scheme, "format": j.Source.Format, "bounds": fmt.Sprintf("%f,%f,%f,%f", b[0], b[1], b[2], b[3])} {
			if e := put(d, "metadata", k, v); e != nil {
				return e
			}
		}
		if e := updateZoomMetadata(d); e != nil {
			return e
		}

		return d.exec("DELETE FROM xtak_state WHERE k IN ('signature','cursor','scanned')")
	}); e != nil {
		return e
	}
	var e error
	j.Done, e = countSQL(d, "SELECT count(*) FROM tiles")
	if e != nil {
		return e
	}
	j.Failed, e = countSQL(d, "SELECT count(*) FROM xtak_fail WHERE kind='failed'")
	if e != nil {
		return e
	}
	j.Missing, e = countSQL(d, "SELECT count(*) FROM xtak_fail WHERE kind='missing'")
	if e != nil {
		return e
	}
	rs, e := d.query("SELECT min(zoom_level),max(zoom_level) FROM tiles")
	if e != nil {
		return e
	}
	j.ActualMin, _ = strconv.Atoi(rs[0][0])
	j.ActualMax, _ = strconv.Atoi(rs[0][1])
	j.ActualRange = true
	j.RunKey = ""
	j.RetryTiles = nil
	j.PartialAccepted = false
	j.Updated = now()
	j.Status = "Incomplete"
	j.Message = "Imported coverage; geographic completeness not verified. Accept partial or extend to verify coverage."
	return finalize(d)
}
func (a *App) importJournalPath() string { return filepath.Join(a.dir, "map-import.json") }
func (a *App) applyImportJob(j Job) error {
	old := append([]*Job(nil), a.state.Jobs...)
	found := false
	for i, v := range a.state.Jobs {
		if v.ID == j.ID {
			a.state.Jobs[i] = &j
			found = true
			break
		}
	}
	if !found {
		a.state.Jobs = append(a.state.Jobs, &j)
	}
	if e := a.save(); e != nil {
		a.state.Jobs = old
		return e
	}
	return nil
}
func (a *App) recoverImport() error {
	raw, e := os.ReadFile(a.importJournalPath())
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	var j importJournal
	if e = json.Unmarshal(raw, &j); e != nil {
		return e
	}
	if j.LibraryID != a.libraryID {
		return fmt.Errorf("import recovery library identity mismatch")
	}
	if e = a.libraryError(); e != nil {
		return fmt.Errorf("reconnect library before recovering import: %w", e)
	}
	if _, e = relativeInside(a.state.Library, j.Job.Path); e != nil {
		return e
	}
	h, _, e := digest(j.Job.Path)
	if e != nil && !os.IsNotExist(e) {
		return e
	}
	if h == j.NewHash {
		if e = a.applyImportJob(j.Job); e != nil {
			return e
		}
		a.importProgress = ImportProgress{Phase: "Recovered", Message: "Recovered published map and registration"}
	} else if h == j.OldHash {
		a.importProgress = ImportProgress{Phase: "Recovered", Message: "Original map retained; interrupted staging file may remain: " + j.Stage}
	} else {
		return fmt.Errorf("import recovery found unexpected database; preserve files and inspect %s", a.importJournalPath())
	}
	return os.Remove(a.importJournalPath())
}
func (a *App) executeImport(ctx context.Context, p ImportRequest, pr *ImportProgress, emit func()) error {
	if p.Action == "merge" {
		pr.Phase = "Comparing coordinates"
		emit()
		preview, err := a.importSpecMode(p, ctx, true)
		if err != nil {
			return err
		}
		if !p.Confirm {
			return fmt.Errorf("confirm matching imagery and stored row schemes")
		}
		if preview.plan.Registered && preview.plan.CanMerge && preview.plan.Compared && preview.plan.Missing == 0 {
			pr.Total = preview.plan.Incoming.Tiles
			pr.Processed = pr.Total
			pr.Duplicates = pr.Total
			pr.Message = "All incoming tile coordinates already exist; no merge necessary. No files copied or modified."
			return ctx.Err()
		}
		pr.Phase = "Verifying inputs"
		emit()
	}
	s, e := a.importSpec(p, ctx)
	if e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	pr.Total = s.plan.Incoming.Tiles
	if s.existing && s.plan.Identical && s.plan.Registered {
		pr.Message = "Identical map already imported"
		return nil
	}
	if s.existing && p.Action == "import" {
		return fmt.Errorf("destination exists; choose Merge Missing Tiles, Replace, or a separate name")
	}
	if !s.existing && p.Action != "import" {
		return fmt.Errorf("destination no longer exists; recheck import")
	}
	if s.existing && !p.Confirm {
		return fmt.Errorf("confirm matching imagery and stored row schemes")
	}
	if p.Action == "merge" && !s.plan.CanMerge {
		return fmt.Errorf("cannot merge: %s", s.plan.Reason)
	}
	if p.Action == "replace" && (!s.plan.CanReplace || !p.ReplaceConfirm) {
		return fmt.Errorf("replacement requires compatible source/format and explicit confirmation")
	}
	if p.Action == "register" && (s.plan.Registered || !s.existing) {
		return fmt.Errorf("select an unregistered existing map")
	}
	if p.Action == "register" {
		j := s.target
		v := s.plan.Existing
		if p.SourceID != "" && v.Format != s.incoming.Source.Format {
			return fmt.Errorf("selected provider format differs from existing map")
		}
		j.Source.Format = v.Format
		j.Source.Scheme = v.Scheme
		j.Lo = v.Min
		j.Hi = v.Max
		j.Done = v.Tiles
		j.Estimate = float64(v.Tiles)
		j.ActualRange = true
		j.ActualMin = v.Min
		j.ActualMax = v.Max
		j.Status = "Incomplete"
		j.Message = "Registered existing file; geographic completeness not verified"
		j.Updated = now()
		a.mu.Lock()
		defer a.mu.Unlock()
		if e = ctx.Err(); e != nil {
			return e
		}
		if e = a.libraryError(); e != nil {
			return e
		}
		pr.CanCancel = false
		pr.Phase = "Publishing"
		a.importProgress = *pr
		if e = a.applyImportJob(j); e != nil {
			return e
		}
		pr.Message = "Registered existing map; incoming file not copied"
		return nil
	}
	if s.plan.Free < s.plan.Required {
		return fmt.Errorf("insufficient free space for verified staging (need %d bytes)", s.plan.Required)
	}
	if fat32(s.target.Path) && s.plan.Required >= 1<<32 {
		return fmt.Errorf("staged map may exceed FAT32 file limit")
	}
	if e = os.MkdirAll(filepath.Dir(s.target.Path), 0755); e != nil {
		return e
	}
	if e = cleanExisting(filepath.Dir(s.target.Path)); e != nil {
		return e
	}
	stageDir, e := os.MkdirTemp(filepath.Dir(s.target.Path), ".r8-import-")
	if e != nil {
		return e
	}
	stage := filepath.Join(stageDir, "staging.mbtiles")
	retain := false
	defer func() {
		if !retain {
			_ = os.RemoveAll(stageDir)
		}
	}()
	src, expected := s.incoming.Path, s.newHash
	scheme := s.incoming.Source.Scheme
	b := s.newBounds
	if p.Action == "merge" || p.Action == "register" {
		src, expected = s.target.Path, s.oldHash
		scheme = s.plan.Existing.Scheme
		b = s.oldBounds
	}
	if p.Action == "replace" && s.plan.Existing.Scheme != scheme {
		return fmt.Errorf("replacement must use existing storage orientation; merge supports cross-scheme translation")
	}
	if e = stageImportCopy(ctx, src, stage, expected, pr, emit); e != nil {
		return e
	}
	j := s.target
	if !s.plan.Registered && p.Action != "register" && !s.existing {
		j = s.incoming
		j.Path = s.target.Path
	}
	if !s.plan.Registered {
		j.Lo = s.plan.Incoming.Min
		j.Hi = s.plan.Incoming.Max
		j.Estimate = float64(s.plan.Incoming.Tiles)
	}
	if j.imported() {
		j.Source.Scheme = scheme
	}
	j.Source.Format = s.plan.Incoming.Format
	if p.Action == "register" {
		j.Source.Format = s.plan.Existing.Format
		j.Lo = s.plan.Existing.Min
		j.Hi = s.plan.Existing.Max
	}
	d, e := openDB(stage, false)
	if e != nil {
		return e
	}
	func() {
		defer d.close()
		e = d.exec("PRAGMA trusted_schema=OFF; PRAGMA journal_mode=DELETE; PRAGMA synchronous=FULL; PRAGMA temp_store=FILE")
		if e != nil {
			return
		}
		if p.Action == "merge" {
			e = mergeTiles(ctx, d, s.incoming.Path, s.target.Path, s.incoming.Source.Scheme, scheme, s.plan.Existing.Tiles, pr, emit)
			if e != nil {
				return
			}
			b = unionBounds(b, s.newBounds)
			if pr.Added == 0 && s.plan.Registered {
				return
			}
		}
		if !s.plan.Registered && p.Action == "merge" {
			j.Lo = min(s.plan.Incoming.Min, s.plan.Existing.Min)
			j.Hi = max(s.plan.Incoming.Max, s.plan.Existing.Max)
		}
		pr.Phase = "Verifying database"
		emit()
		e = reconcileImport(d, &j, b, scheme, p.Action == "replace" || !s.plan.Registered)
		if e == nil && p.Action == "import" {
			j.Status = "Complete"
			j.Message = "Imported MBTiles; geographic completeness not verified"
		}
	}()
	if e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if p.Action == "merge" && pr.Added == 0 && s.plan.Registered {
		pr.Message = "No missing tiles; existing map unchanged"
		return nil
	}
	if e = checkSQLite(stage); e != nil {
		return e
	}
	h, _, e := digest(stage)
	if e != nil {
		return e
	}
	// Revalidate input and original immediately before publication; external writers are unsupported.
	for _, v := range []struct{ path, hash string }{{s.incoming.Path, s.newHash}, {s.target.Path, s.oldHash}} {
		if v.hash == "" {
			if _, er := os.Lstat(v.path); !os.IsNotExist(er) {
				return fmt.Errorf("destination appeared during import")
			}
			continue
		}
		if e = noSidecars(v.path); e != nil {
			return e
		}
		actual, _, er := digest(v.path)
		if er != nil || actual != v.hash {
			return fmt.Errorf("source or destination changed during import: %s", v.path)
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if e = ctx.Err(); e != nil {
		return e
	}
	if e = a.libraryError(); e != nil {
		return e
	}
	pr.Phase = "Publishing"
	pr.CanCancel = false
	a.importProgress = *pr
	journal := importJournal{LibraryID: a.libraryID, OldHash: s.oldHash, NewHash: h, Stage: stage, Job: j}
	raw, e := json.Marshal(journal)
	if e != nil {
		return e
	}
	if e = atomicWrite(a.importJournalPath(), raw); e != nil {
		return e
	}
	retain = true
	if s.existing {
		e = replaceStateFile(stage, j.Path)
	} else {
		e = publishNewMap(stage, j.Path)
	}
	if e != nil {
		a.importRecovery = true
		return fmt.Errorf("publication failed; restart to recover: %w", e)
	}
	if e = a.applyImportJob(j); e != nil {
		a.importRecovery = true
		return fmt.Errorf("profile commit failed; restart to recover: %w", e)
	}
	if e = os.Remove(a.importJournalPath()); e != nil {
		a.importRecovery = true
		return e
	}
	retain = false
	pr.Message = fmt.Sprintf("Map ready — %d tiles, zoom %d–%d", j.Done, j.ActualMin, j.ActualMax)
	return nil
}
