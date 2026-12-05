package main

import (
	"os"
	"strconv"
	"sync"
	"time"
)

// Display-only cache. Never used to bypass SHA-256 or integrity verification.
// One bounded background worker at a time, serialised against mutating HTTP
// requests and the download scheduler. No changes to the profile schema.
type storedMetadata struct {
	Min    int    `json:"min"`
	Max    int    `json:"max"`
	Tiles  int64  `json:"tiles"`
	Status string `json:"status"`
}
type metadataEntry struct {
	info  os.FileInfo
	value storedMetadata
	at    time.Time
}
type metadataCache struct {
	mu      sync.Mutex
	entries map[string]metadataEntry
	pending bool
}

func storedMetadataAt(path string) (storedMetadata, error) {
	d, e := openDB(path, true)
	if e != nil {
		return storedMetadata{}, e
	}
	defer d.close()
	if e = d.exec("PRAGMA trusted_schema=OFF; PRAGMA query_only=ON"); e != nil {
		return storedMetadata{}, e
	}
	r, e := d.query("SELECT count(*),min(zoom_level),max(zoom_level) FROM tiles")
	if e != nil {
		return storedMetadata{}, e
	}
	if len(r) != 1 || len(r[0]) != 3 {
		return storedMetadata{Status: "unavailable"}, nil
	}
	n, e := strconv.ParseInt(r[0][0], 10, 64)
	if e != nil {
		return storedMetadata{}, e
	}
	if n == 0 {
		return storedMetadata{Status: "empty"}, nil
	}
	lo, e := strconv.Atoi(r[0][1])
	if e != nil {
		return storedMetadata{}, e
	}
	hi, e := strconv.Atoi(r[0][2])
	if e != nil {
		return storedMetadata{}, e
	}
	if e = validZoom(lo, hi); e != nil {
		return storedMetadata{}, e
	}
	return storedMetadata{Min: lo, Max: hi, Tiles: n, Status: "ok"}, nil
}
func (a *App) annotateStorage(s *StorageSnapshot, jobs []Job) {
	c := &a.metadata
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]metadataEntry{}
	}
	var candidate *Job
	for _, j := range jobs {
		m := s.Maps[j.ID]
		if m.Status != "ok" {
			continue
		}
		m.Metadata = &storedMetadata{Status: "pending"}
		if e, ok := c.entries[j.Path]; ok && stableFile(j.Path, e.info) {
			// Retry errors after a bounded delay rather than hammering a corrupt DB.
			if e.value.Status != "unavailable" || time.Since(e.at) < 30*time.Second {
				v := e.value
				m.Metadata = &v
			}
		}
		if m.Metadata.Status == "pending" && m.Sidecar == 0 && j.Status != "Downloading" && candidate == nil {
			v := j
			candidate = &v
		}
		s.Maps[j.ID] = m
	}
	if candidate == nil || c.pending {
		return
	}
	c.pending = true
	go a.refreshStoredMetadata(*candidate)
}
func (a *App) refreshStoredMetadata(j Job) {
	c := &a.metadata
	defer func() { c.mu.Lock(); c.pending = false; c.mu.Unlock() }()
	a.requestMu.Lock()
	defer a.requestMu.Unlock()
	a.mu.Lock()
	current := a.job(j.ID)
	if a.stopping || a.active != "" || a.importing || a.migrating || a.exporting || a.importRecovery || a.libraryError() != nil || current == nil || current.Path != j.Path {
		a.mu.Unlock()
		return
	}
	a.metadataBusy = true
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.metadataBusy = false; a.mu.Unlock(); a.notify() }()
	before, e := os.Stat(j.Path)
	if e != nil || noSidecars(j.Path) != nil {
		return
	}
	v, e := storedMetadataAt(j.Path)
	if e != nil {
		v = storedMetadata{Status: "unavailable"}
	}
	if !stableFile(j.Path, before) {
		return
	}
	c.mu.Lock()
	c.entries[j.Path] = metadataEntry{before, v, time.Now()}
	c.mu.Unlock()
}
