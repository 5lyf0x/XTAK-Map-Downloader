package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type MapRecord struct {
	ID          string `json:"id"`
	RegionID    string `json:"region_id"`
	SourceID    string `json:"source_id"`
	Name        string `json:"name"`
	File        string `json:"file"`
	Format      string `json:"format"`
	Scheme      string `json:"scheme"`
	TileSize    int    `json:"tile_size"`
	Bounds      string `json:"bounds"`
	Min         int    `json:"min_zoom"`
	Max         int    `json:"max_zoom"`
	Tiles       int64  `json:"tile_count"`
	Status      string `json:"status"`
	Attribution string `json:"attribution"`
	Created     string `json:"created"`
	Size        int64  `json:"size"`
	SHA         string `json:"sha256"`
}
type RegionRecord struct {
	ID   string      `json:"id"`
	Name string      `json:"name"`
	Maps []MapRecord `json:"maps"`
}
type Manifest struct {
	Version int            `json:"version"`
	Type    string         `json:"type"`
	Created string         `json:"created"`
	Regions []RegionRecord `json:"regions"`
}

func digest(p string) (string, int64, error) {
	f, e := os.Open(p)
	if e != nil {
		return "", 0, e
	}
	defer f.Close()
	h := sha256.New()
	n, e := io.Copy(h, f)
	return fmt.Sprintf("%x", h.Sum(nil)), n, e
}
func inspect(j Job, ts ...*exportTracker) (MapRecord, error) {
	return inspectMode(j, tracker(ts), true)
}

func inspectMode(j Job, t *exportTracker, full bool, omitHash ...bool) (MapRecord, error) {
	if e := t.check(); e != nil {
		return MapRecord{}, e
	}
	m := MapRecord{ID: j.ID, RegionID: j.Region.ID, SourceID: j.Source.ID, Name: j.Source.Name, File: filepath.Base(j.Path), Scheme: "tms", TileSize: 256, Status: "partial", Created: j.Updated}
	if j.Status == "Complete" {
		m.Status = "complete"
	}
	d, e := openDB(j.Path, true)
	if e != nil {
		return m, e
	}
	defer d.close()
	if e = d.exec("PRAGMA trusted_schema=OFF; PRAGMA query_only=ON"); e != nil {
		return m, e
	}
	if full {
		v, er := d.scalar("PRAGMA quick_check")
		if er != nil || v != "ok" {
			return m, fmt.Errorf("integrity check failed: %s", v)
		}
	}
	rows, e := d.query("SELECT name,value FROM metadata")
	if e != nil {
		return m, e
	}
	for _, r := range rows {
		switch r[0] {
		case "format":
			m.Format = r[1]
		case "bounds":
			m.Bounds = r[1]
		case "attribution":
			m.Attribution = r[1]
		case "scheme":
			m.Scheme = r[1]
		}
	}
	if m.Format == "jpeg" {
		m.Format = "jpg"
	}
	if m.Format != "jpg" && m.Format != "png" && m.Format != "webp" {
		return m, fmt.Errorf("unsupported raster format")
	}
	if m.Scheme != "tms" && m.Scheme != "xyz" {
		return m, fmt.Errorf("invalid row scheme")
	}
	r, e := d.query("SELECT count(*),min(zoom_level),max(zoom_level) FROM tiles")
	if e != nil || len(r) == 0 {
		return m, fmt.Errorf("invalid tiles table")
	}
	sig, e := d.scalar("SELECT hex(substr(tile_data,1,12)) FROM tiles LIMIT 1")
	if e != nil {
		return m, e
	}
	if (m.Format == "png" && !strings.HasPrefix(sig, "89504E470D0A1A0A")) || (m.Format == "jpg" && !strings.HasPrefix(sig, "FFD8FF")) || (m.Format == "webp" && (!strings.HasPrefix(sig, "52494646") || !strings.HasSuffix(sig, "57454250"))) {
		return m, fmt.Errorf("sample tile does not match raster metadata")
	}
	m.Tiles, _ = strconv.ParseInt(r[0][0], 10, 64)
	if m.Tiles == 0 {
		return m, fmt.Errorf("empty map")
	}
	m.Min, _ = strconv.Atoi(r[0][1])
	m.Max, _ = strconv.Atoi(r[0][2])
	if e = validZoom(m.Min, m.Max); e != nil {
		return m, e
	}
	if _, e = os.Stat(j.Path + "-wal"); e == nil {
		return m, fmt.Errorf("database has WAL; finalize before exporting")
	}
	if !full || (len(omitHash) > 0 && omitHash[0]) {
		st, er := os.Stat(j.Path)
		if er != nil {
			return m, er
		}
		m.Size = st.Size()
		return m, t.check()
	}
	f, e := os.Open(j.Path)
	if e != nil {
		return m, e
	}
	defer f.Close()
	h := sha256.New()
	m.Size, e = t.transfer(h, f, "prepare")
	m.SHA = fmt.Sprintf("%x", h.Sum(nil))
	return m, e
}
func jsonBytes(v any) []byte { b, _ := json.MarshalIndent(v, "", "  "); return append(b, '\n') }
func groupRecords(jobs []Job, ts ...*exportTracker) (Manifest, map[string]string, error) {
	t := tracker(ts)
	m := Manifest{1, "XTAK-VEIL-MAPS", now(), []RegionRecord{}}
	paths := map[string]string{}
	idx := map[string]int{}
	seen := map[string]bool{}
	for i, j := range jobs {
		t.current(i+1, j.Region.Properties.Name+" / "+j.Source.Name)
		var r MapRecord
		var e error
		if t.p.StreamHash {
			if t.sources == nil {
				t.sources = map[string]os.FileInfo{}
			}
			release, err := guardRead(j.Path)
			if err != nil {
				return m, nil, err
			}
			t.guards = append(t.guards, release)
			before, err := os.Stat(j.Path)
			if err != nil {
				return m, nil, err
			}
			if err = noSidecars(j.Path); err != nil {
				return m, nil, err
			}
			t.sources[j.Path] = before
			r, e = inspectMode(j, t, true, true)
			if e == nil {
				e = t.sourceStable(j.Path)
			}
		} else {
			r, e = inspect(j, t)
		}
		if e != nil {
			return m, nil, fmt.Errorf("%s: %w", j.Source.Name, e)
		}
		key := safeName(j.Region.Properties.Name)
		rel := key + "/" + r.File
		if seen[strings.ToLower(rel)] {
			return m, nil, fmt.Errorf("duplicate export path")
		}
		seen[strings.ToLower(rel)] = true
		paths[rel] = j.Path
		i, ok := idx[key]
		if !ok {
			i = len(m.Regions)
			idx[key] = i
			m.Regions = append(m.Regions, RegionRecord{j.Region.ID, key, []MapRecord{}})
		}
		m.Regions[i].Maps = append(m.Regions[i].Maps, r)
	}
	return m, paths, nil
}
func checksumText(m Manifest) []byte {
	lines := []string{}
	for _, r := range m.Regions {
		for _, v := range r.Maps {
			lines = append(lines, v.SHA+"  "+r.Name+"/"+v.File)
		}
	}
	sort.Strings(lines)
	return []byte(strings.Join(lines, "\n") + "\n")
}
func writeZip(path string, m Manifest, paths map[string]string, ts ...*exportTracker) error {
	t := tracker(ts)
	t.phase("Copying")
	index := 0
	if !strings.EqualFold(filepath.Ext(path), ".zip") {
		return fmt.Errorf("export filename must end in .zip")
	}
	if e := os.MkdirAll(filepath.Dir(path), 0755); e != nil {
		return e
	}
	if fat32(path) {
		return fmt.Errorf("export ZIP on exFAT or NTFS (FAT32 file limit)")
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".zip-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	defer f.Close()
	z := zip.NewWriter(f)
	write := func(name string, b []byte) error {
		w, e := z.CreateHeader(&zip.FileHeader{Name: "XTAK-VEIL-MAPS/" + name, Method: zip.Store})
		if e != nil {
			return e
		}
		_, e = w.Write(b)
		return e
	}
	for ri := range m.Regions {
		r := &m.Regions[ri]
		for vi := range r.Maps {
			v := &r.Maps[vi]
			rel := r.Name + "/" + v.File
			index++
			t.current(index, r.Name+" / "+v.Name)
			if e := t.sourceStable(paths[rel]); e != nil {
				return e
			}
			src, e := os.Open(paths[rel])
			if e != nil {
				return e
			}
			w, e := z.CreateHeader(&zip.FileHeader{Name: "XTAK-VEIL-MAPS/" + rel, Method: zip.Store})
			if e == nil {
				h := sha256.New()
				var n int64
				n, e = t.transfer(io.MultiWriter(w, h), src, "copy")
				actual := fmt.Sprintf("%x", h.Sum(nil))
				if e == nil && ((v.SHA != "" && actual != v.SHA) || n != v.Size) {
					e = fmt.Errorf("source changed during export")
				}
				if e == nil {
					v.SHA = actual
					e = t.sourceStable(paths[rel])
				}
			}
			src.Close()
			if e != nil {
				return e
			}
		}
		if e = write(r.Name+"/manifest.json", jsonBytes(r)); e != nil {
			return e
		}
	}
	if e = write("manifest.json", jsonBytes(m)); e != nil {
		return e
	}
	if e = write("SHA256SUMS", checksumText(m)); e != nil {
		return e
	}
	if e = z.Close(); e != nil {
		return e
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	zr, e := zip.OpenReader(f.Name())
	if e != nil {
		return e
	}
	t.phase("Verifying")
	expected := map[string]MapRecord{}
	for _, r := range m.Regions {
		for _, v := range r.Maps {
			expected["XTAK-VEIL-MAPS/"+r.Name+"/"+v.File] = v
		}
	}
	index = 0
	for _, v := range zr.File {
		r, e := v.Open()
		if e != nil {
			zr.Close()
			return e
		}
		if strings.HasSuffix(v.Name, ".mbtiles") {
			index++
			t.current(index, strings.TrimPrefix(v.Name, "XTAK-VEIL-MAPS/"))
			h := sha256.New()
			var n int64
			n, e = t.transfer(h, r, "verify")
			want, ok := expected[v.Name]
			if e == nil && (!ok || n != want.Size || fmt.Sprintf("%x", h.Sum(nil)) != want.SHA) {
				e = fmt.Errorf("archive checksum mismatch: %s", v.Name)
			}
		} else {
			_, e = t.transfer(io.Discard, r, "")
		}
		r.Close()
		if e != nil {
			zr.Close()
			return e
		}
	}
	zr.Close()
	if e = t.beginCommit(); e != nil {
		return e
	}
	return os.Rename(f.Name(), path)
}
func stageVerified(src, dst, hash string, size int64, t *exportTracker) (string, error) {
	return stageVerifiedHash(src, dst, &hash, size, t)
}
func stageVerifiedHash(src, dst string, hash *string, size int64, t *exportTracker) (staged string, err error) {
	if e := t.check(); e != nil {
		return "", e
	}
	if filepath.Clean(src) == filepath.Clean(dst) {
		return "", fmt.Errorf("destination is the source")
	}
	if a, e := os.Stat(src); e == nil {
		if b, e := os.Stat(dst); e == nil && os.SameFile(a, b) {
			return "", fmt.Errorf("destination is the source")
		}
	}
	if e := os.MkdirAll(filepath.Dir(dst), 0755); e != nil {
		return "", e
	}
	if fat32(dst) && size > 4294967295 {
		return "", fmt.Errorf("FAT32 cannot hold %s", filepath.Base(dst))
	}
	if freeSpace(filepath.Dir(dst)) < uint64(size) {
		return "", fmt.Errorf("not enough free space for safe replacement")
	}
	f, e := os.CreateTemp(filepath.Dir(dst), ".copy-*")
	if e != nil {
		return "", e
	}
	defer func() {
		f.Close()
		if err != nil {
			os.Remove(f.Name())
		}
	}()
	r, e := os.Open(src)
	if e != nil {
		return "", e
	}
	if e = t.sourceStable(src); e != nil {
		r.Close()
		return "", e
	}
	hSource := sha256.New()
	t.phase("Copying")
	n, e := t.transfer(io.MultiWriter(f, hSource), r, "copy")
	r.Close()
	if e != nil {
		return "", e
	}
	actual := fmt.Sprintf("%x", hSource.Sum(nil))
	if n != size || (*hash != "" && actual != *hash) {
		return "", fmt.Errorf("source changed during copy")
	}
	if e = t.sourceStable(src); e != nil {
		return "", e
	}
	*hash = actual
	if e = f.Sync(); e != nil {
		return "", e
	}
	if e = f.Close(); e != nil {
		return "", e
	}
	r, e = os.Open(f.Name())
	if e != nil {
		return "", e
	}
	t.phase("Verifying")
	h := sha256.New()
	n, e = t.transfer(h, r, "verify")
	r.Close()
	if e != nil {
		return "", e
	}
	if n != size || fmt.Sprintf("%x", h.Sum(nil)) != *hash {
		return "", fmt.Errorf("checksum mismatch")
	}
	return f.Name(), nil
}
func copyVerified(src, dst, hash string, size int64) error {
	p, e := stageVerified(src, dst, hash, size, tracker(nil))
	if e != nil {
		return e
	}
	defer os.Remove(p)
	return os.Rename(p, dst)
}
func writeUSB(path string, m Manifest, paths map[string]string, ts ...*exportTracker) error {
	t := tracker(ts)
	root := exportRoot(path)
	if e := os.MkdirAll(root, 0755); e != nil {
		return e
	}
	existing := Manifest{1, "XTAK-VEIL-MAPS", now(), []RegionRecord{}}
	p := filepath.Join(root, "manifest.json")
	if b, e := os.ReadFile(p); e == nil {
		if e = json.Unmarshal(b, &existing); e != nil || existing.Version != 1 || existing.Type != "XTAK-VEIL-MAPS" {
			return fmt.Errorf("existing manifest invalid; use separate destination")
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	for _, old := range existing.Regions {
		if safeName(old.Name) != old.Name {
			return fmt.Errorf("unsafe existing region name")
		}
		for _, v := range old.Maps {
			if filepath.Base(v.File) != v.File || safeName(v.File) != v.File {
				return fmt.Errorf("unsafe existing map path")
			}
		}
		for _, r := range m.Regions {
			if (old.ID != r.ID && strings.EqualFold(old.Name, r.Name)) || (old.ID == r.ID && old.Name != r.Name) {
				return fmt.Errorf("region ID/name collision")
			}
		}
	}
	staged := map[string]string{}
	defer func() {
		for _, p := range staged {
			os.Remove(p)
		}
	}()
	index := 0
	for ri := range m.Regions {
		r := &m.Regions[ri]
		for vi := range r.Maps {
			v := &r.Maps[vi]
			index++
			t.current(index, r.Name+" / "+v.Name)
			src := paths[r.Name+"/"+v.File]
			dst := filepath.Join(root, r.Name, v.File)
			if t.p.StreamHash {
				if old, ok := manifestCandidate(existing, r.ID, *v); ok {
					skip, e := verifyUnchangedLocal(t, src, dst, v, old)
					if e != nil {
						return e
					}
					if skip {
						t.skip(v.Size)
						continue
					}
				}
			}
			p, e := stageVerifiedHash(src, dst, &v.SHA, v.Size, t)
			if e != nil {
				return e
			}
			staged[dst] = p
		}
	}
	if e := t.beginCommit(); e != nil {
		return e
	}
	for _, r := range m.Regions {
		for _, v := range r.Maps {
			dst := filepath.Join(root, r.Name, v.File)
			if stage, ok := staged[dst]; ok {
				if e := os.Rename(stage, dst); e != nil {
					return e
				}
			}
		}
		found := false
		for i, old := range existing.Regions {
			if old.ID != r.ID && strings.EqualFold(old.Name, r.Name) {
				return fmt.Errorf("region name collision")
			}
			if old.ID == r.ID {
				found = true
				for _, newMap := range r.Maps {
					matched := false
					for k, oldMap := range old.Maps {
						if oldMap.ID == newMap.ID || strings.EqualFold(oldMap.File, newMap.File) {
							old.Maps[k] = newMap
							matched = true
							break
						}
					}
					if !matched {
						old.Maps = append(old.Maps, newMap)
					}
				}
				existing.Regions[i] = old
				r = old
				break
			}
		}
		if !found {
			existing.Regions = append(existing.Regions, r)
		}
		if e := atomicWrite(filepath.Join(root, r.Name, "manifest.json"), jsonBytes(r)); e != nil {
			return e
		}
		existing.Created = now()
		if e := atomicWrite(p, jsonBytes(existing)); e != nil {
			return e
		}
		if e := atomicWrite(filepath.Join(root, "SHA256SUMS"), checksumText(existing)); e != nil {
			return e
		}
	}
	return nil
}
