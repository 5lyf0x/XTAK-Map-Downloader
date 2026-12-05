package main

import (
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func (j *Job) imported() bool { return strings.HasPrefix(j.Source.ID, "import-") }
func (j *Job) providerID() string {
	if j.imported() {
		return j.DownloadSourceID
	}
	return j.Source.ID
}
func storedRow(scheme string, t Tile) int64 {
	if scheme == "xyz" {
		return t.Y
	}
	return (int64(1) << t.Z) - 1 - t.Y
}
func cleanFormat(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "jpeg" {
		return "jpg"
	}
	return s
}
func samePath(a, b string) bool { return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) }

// Read-only preflight; never infer geographic orientation from tile coordinates.
// Only ordinary, flat, writable raster MBTiles layouts are supported for extension.
func checkImported(d *DB, j *Job, s Source) ([4]float64, error) {
	return checkImportedLayout(d, j, s, false)
}
func checkImportedLayout(d *DB, j *Job, s Source, allowMissing bool, preview ...bool) ([4]float64, error) {
	var b [4]float64
	fail := func(msg string) ([4]float64, error) { return b, fmt.Errorf("cannot extend imported map: %s", msg) }
	light := len(preview) > 0 && preview[0]
	var v string
	var e error
	if !light {
		v, e = d.scalar("PRAGMA quick_check")
		if e != nil || v != "ok" {
			return fail("SQLite integrity check failed")
		}
	}
	for _, table := range []string{"tiles", "metadata"} {
		v, e = d.scalar("SELECT sql FROM sqlite_master WHERE type='table' AND name=" + q(table))
		if e != nil || !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(v)), "CREATE TABLE") {
			return fail("requires ordinary flat tiles and metadata tables (views/normalized layouts are not writable)")
		}
		rows, e := d.query("PRAGMA table_xinfo(" + q(table) + ")")
		if e != nil {
			return b, e
		}
		expected := map[string]bool{}
		if table == "tiles" {
			for _, k := range []string{"zoom_level", "tile_column", "tile_row", "tile_data"} {
				expected[k] = true
			}
		} else {
			expected["name"] = true
			expected["value"] = true
		}
		if len(rows) != len(expected) {
			return fail("unsupported columns in " + table)
		}
		for _, r := range rows {
			if len(r) < 7 || !expected[r[1]] || r[6] != "0" {
				return fail("unsupported columns in " + table)
			}
			delete(expected, r[1])
		}
		rows, e = d.query("PRAGMA foreign_key_list(" + q(table) + ")")
		if e != nil || len(rows) > 0 {
			return fail("foreign-key layout is not supported")
		}
		rows, e = d.query("PRAGMA index_list(" + q(table) + ")")
		if e != nil {
			return b, e
		}
		for _, r := range rows {
			if r[2] != "1" {
				continue
			}
			cols, e := d.query("PRAGMA index_info(" + q(r[1]) + ")")
			if e != nil {
				return b, e
			}
			wanted := map[string]bool{"name": true}
			if table == "tiles" {
				wanted = map[string]bool{"zoom_level": true, "tile_column": true, "tile_row": true}
			}
			if len(cols) != len(wanted) || r[4] != "0" {
				return fail("unsupported unique index on " + table)
			}
			for _, c := range cols {
				if !wanted[c[2]] {
					return fail("unsupported unique index on " + table)
				}
				delete(wanted, c[2])
			}
		}
	}
	v, e = d.scalar("SELECT 1 FROM sqlite_master WHERE type='trigger' AND tbl_name IN ('tiles','metadata','xtak_state','xtak_fail','xtak_fail_history') LIMIT 1")
	if e != nil || v != "" {
		return fail("database triggers are not supported")
	}
	meta := map[string]string{}
	rows, e := d.query("SELECT name,value FROM metadata WHERE name IN ('format','scheme','bounds','tile_size','tilesize')")
	if e != nil {
		return b, e
	}
	for _, r := range rows {
		if old, ok := meta[r[0]]; ok && old != r[1] {
			return fail("conflicting " + r[0] + " metadata")
		}
		meta[r[0]] = r[1]
	}
	scheme := strings.ToLower(strings.TrimSpace(meta["scheme"]))
	if scheme == "" && allowMissing {
		scheme = j.Source.Scheme
	}
	if (scheme != "xyz" && scheme != "tms") || scheme != j.Source.Scheme {
		return fail("stored XYZ/TMS scheme is missing or disagrees with the import selection; verify the original map")
	}
	if cleanFormat(meta["format"]) != s.Format || cleanFormat(j.Source.Format) != s.Format {
		return fail("selected provider raster format does not match the existing map")
	}
	for _, k := range []string{"tile_size", "tilesize"} {
		if v := meta[k]; v != "" && v != "256" {
			return fail("only 256-pixel tiles can be extended")
		}
	}
	condition := "SELECT 1 FROM tiles WHERE typeof(zoom_level)!='integer' OR zoom_level<0 OR zoom_level>44 OR typeof(tile_column)!='integer' OR typeof(tile_row)!='integer' OR tile_column<0 OR tile_row<0 OR tile_column >= (1 << zoom_level) OR tile_row >= (1 << zoom_level)"
	if !light {
		condition += " OR typeof(tile_data)!='blob' OR length(tile_data)=0"
	}
	v, e = d.scalar(condition + " LIMIT 1")
	if e != nil || v != "" {
		return fail("invalid tile coordinates or payloads")
	}
	v, e = d.scalar("SELECT 1 FROM tiles GROUP BY zoom_level,tile_column,tile_row HAVING count(*)>1 LIMIT 1")
	if e != nil || v != "" {
		return fail("duplicate tile coordinates")
	}
	rows, e = d.query("SELECT zoom_level,min(tile_column),max(tile_column),min(tile_row),max(tile_row) FROM tiles GROUP BY zoom_level")
	if e != nil || len(rows) == 0 {
		return fail("empty or invalid tiles table")
	}
	b = [4]float64{180, 90, -180, -90}
	lat := func(y, n float64) float64 { return math.Atan(math.Sinh(math.Pi*(1-2*y/n))) * 180 / math.Pi }
	for _, r := range rows {
		z, _ := strconv.Atoi(r[0])
		x0, _ := strconv.ParseFloat(r[1], 64)
		x1, _ := strconv.ParseFloat(r[2], 64)
		y0, _ := strconv.ParseFloat(r[3], 64)
		y1, _ := strconv.ParseFloat(r[4], 64)
		n := math.Ldexp(1, z)
		if scheme == "tms" {
			y0, y1 = n-1-y1, n-1-y0
		}
		b = unionBounds(b, [4]float64{x0/n*360 - 180, lat(y1+1, n), (x1+1)/n*360 - 180, lat(y0, n)})
		// Sample at each zoom (bounded payload; not an exhaustive image audit).
		samples, e := d.query(fmt.Sprintf("SELECT hex(CASE WHEN length(tile_data)<=16777216 THEN tile_data ELSE NULL END) FROM tiles WHERE zoom_level=%d LIMIT 3", z))
		if e != nil {
			return b, e
		}
		for _, r := range samples {
			data, e := hex.DecodeString(r[0])
			if e != nil || validateImage(data, s.Format) != nil {
				return fail("sample tile does not match provider format or 256-pixel dimensions")
			}
		}
	}
	if p, ok := parseBounds(meta["bounds"]); ok {
		b = unionBounds(b, p)
	}
	return b, nil
}
func parseBounds(v string) (b [4]float64, ok bool) {
	parts := strings.Split(v, ",")
	if len(parts) != 4 {
		return
	}
	for i, p := range parts {
		n, e := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if e != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return b, false
		}
		b[i] = n
	}
	return b, b[0] >= -180 && b[2] <= 180 && b[1] >= -90 && b[3] <= 90 && b[0] <= b[2] && b[1] <= b[3]
}
func unionBounds(a, b [4]float64) [4]float64 {
	return [4]float64{math.Min(a[0], b[0]), math.Min(a[1], b[1]), math.Max(a[2], b[2]), math.Max(a[3], b[3])}
}
func checkImportedFile(j *Job, s Source) error {
	if _, e := os.Stat(j.Path); e != nil {
		return e
	}
	for _, suffix := range []string{"-wal", "-journal"} {
		if _, e := os.Stat(j.Path + suffix); e == nil {
			return fmt.Errorf("database has active working files; close other applications first")
		}
	}
	d, e := openDB(j.Path, true)
	if e != nil {
		return e
	}
	defer d.close()
	if e = d.exec("PRAGMA trusted_schema=OFF; PRAGMA query_only=ON"); e != nil {
		return e
	}
	_, e = checkImported(d, j, s)
	return e
}

// Explicit source association; called with the application lock held.
func (a *App) extendImported(j *Job, s Source, lo, hi int, mode string) (*Job, error) {
	if j == nil || !j.imported() {
		return nil, fmt.Errorf("select an imported map")
	}
	if a.exporting || j.Status == "Downloading" || j.Status == "Queued" || a.active == j.ID {
		return nil, fmt.Errorf("pause current work before extending this map")
	}
	if !s.Allowed {
		return nil, fmt.Errorf("confirm offline download permission for the source")
	}
	if e := validZoom(lo, hi); e != nil {
		return nil, e
	}
	if lo < s.Min || hi > s.Max {
		return nil, fmt.Errorf("requested zoom outside declared source range %d–%d", s.Min, s.Max)
	}
	for _, other := range a.state.Jobs {
		if other.ID != j.ID && (samePath(other.Path, j.Path) || (other.Region.ID == j.Region.ID && other.providerID() == s.ID)) {
			return nil, fmt.Errorf("another registered map already uses this path or region/source; association would be ambiguous")
		}
	}
	if e := checkImportedFile(j, s); e != nil {
		return nil, e
	}
	if j.DownloadSourceID != s.ID {
		j.RunKey = ""
	}
	j.DownloadSourceID = s.ID
	return a.queueJob(j, j.Region, s, lo, hi, mode)
}

func ensureTileIndex(d *DB) error {
	rows, e := d.query("PRAGMA index_list('tiles')")
	if e != nil {
		return e
	}
	for _, r := range rows {
		if r[2] != "1" || r[4] != "0" {
			continue
		}
		cols, e := d.query("PRAGMA index_info(" + q(r[1]) + ")")
		if e != nil {
			return e
		}
		if len(cols) == 3 {
			seen := map[string]bool{}
			for _, c := range cols {
				seen[c[2]] = true
			}
			if seen["zoom_level"] && seen["tile_column"] && seen["tile_row"] {
				return nil
			}
		}
	}
	// Do not accept a preexisting unrelated object with this reserved index name.
	v, e := d.scalar("SELECT 1 FROM sqlite_master WHERE name='xtak_r6_coordinates'")
	if e != nil {
		return e
	}
	if v != "" {
		return fmt.Errorf("reserved coordinate index name is already in use")
	}
	return d.exec("CREATE UNIQUE INDEX xtak_r6_coordinates ON tiles(zoom_level,tile_column,tile_row)")
}
