package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Runtime-only observations; never persisted or written into package manifests.
type Capacity struct {
	Total uint64 `json:"total"`
	Free  uint64 `json:"free"`
}
type MapStorage struct {
	Bytes    int64           `json:"bytes"`
	Sidecar  int64           `json:"sidecar"`
	Status   string          `json:"status"`
	Metadata *storedMetadata `json:"metadata,omitempty"`
}
type StorageSnapshot struct {
	Maps     map[string]MapStorage `json:"maps"`
	Bytes    int64                 `json:"bytes"`
	Unknown  int                   `json:"unknown"`
	Capacity *Capacity             `json:"capacity"`
}

func mapStorage(path string) MapStorage {
	s, e := os.Stat(path)
	if os.IsNotExist(e) {
		return MapStorage{Status: "missing"}
	}
	if e != nil || !s.Mode().IsRegular() {
		return MapStorage{Status: "unavailable"}
	}
	m := MapStorage{Bytes: s.Size(), Status: "ok"}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if f, e := os.Stat(path + suffix); e == nil && f.Mode().IsRegular() {
			m.Sidecar += f.Size()
		}
	}
	return m
}
func mapStorageSnapshot(jobs []Job) StorageSnapshot {
	s := StorageSnapshot{Maps: map[string]MapStorage{}}
	seen := map[string]bool{}
	for _, j := range jobs {
		m := mapStorage(j.Path)
		s.Maps[j.ID] = m
		if m.Status != "ok" {
			s.Unknown++
			continue
		}
		p := filepath.Clean(j.Path)
		if !seen[p] {
			s.Bytes += m.Bytes + m.Sidecar
			seen[p] = true
		}
	}
	return s
}

func storageSnapshot(library string, jobs []Job) StorageSnapshot {
	s := mapStorageSnapshot(jobs)
	s.Capacity, _ = diskCapacity(library)
	return s
}

// Capacity is intentionally queried for the configured library only, never the export target.
type LibraryCapacity struct {
	Path     string    `json:"path"`
	Volume   string    `json:"volume"`
	Capacity *Capacity `json:"capacity"`
}

func (a *App) libraryCapacitySnapshot() LibraryCapacity {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := LibraryCapacity{Path: a.state.Library}
	if a.libraryError() != nil {
		return s
	}
	s.Capacity, _ = diskCapacity(s.Path)
	if s.Capacity != nil {
		s.Volume = libraryVolumeLabel(s.Path)
	}
	return s
}

// Find the existing directory on the requested volume, without creating anything.
func exportDirectory(path, mode string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("enter absolute export path")
	}
	p := filepath.Clean(path)
	switch mode {
	case "zip":
		if !strings.EqualFold(filepath.Ext(p), ".zip") {
			return "", fmt.Errorf("export filename must end in .zip")
		}
		if s, e := os.Stat(p); e == nil && s.IsDir() {
			return "", fmt.Errorf("ZIP destination is a directory")
		}
		p = filepath.Dir(p)
	case "usb":
	default:
		return "", fmt.Errorf("invalid export mode")
	}
	for {
		s, e := os.Stat(p)
		if e == nil {
			if !s.IsDir() {
				return "", fmt.Errorf("destination parent is not a directory")
			}
			return p, nil
		}
		if !os.IsNotExist(e) {
			return "", fmt.Errorf("destination unavailable: %w", e)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", fmt.Errorf("destination volume unavailable")
		}
		p = parent
	}
}

type ExportSpace struct {
	Selected int64     `json:"selected"`
	Required int64     `json:"required"`
	Capacity *Capacity `json:"capacity"`
	Error    string    `json:"error,omitempty"`
}

func estimateExportSpace(jobs []Job, path, mode string, capacity func(string) (*Capacity, error)) ExportSpace {
	s := ExportSpace{}
	if len(jobs) == 0 {
		s.Error = "Select maps"
		return s
	}
	// Reserve all selected file bytes, plus estimated archive/manifest/allocation overhead.
	// Existing files are not credited: r2 stages everything before publication.
	const maxInt = int64(^uint64(0) >> 1)
	for _, j := range jobs {
		m := mapStorage(j.Path)
		if m.Status != "ok" || m.Bytes <= 0 {
			s.Error = "Map file missing, empty or unavailable: " + j.Source.Name
			return s
		}
		if s.Selected > maxInt-m.Bytes {
			s.Error = "Export size overflow"
			return s
		}
		s.Selected += m.Bytes
	}
	overhead := int64(1024*1024) + int64(len(jobs))*65536
	if mode == "usb" { // allow space for existing manifest rewrites as well
		root := exportRoot(path)
		for _, p := range []string{filepath.Join(root, "manifest.json"), filepath.Join(root, "SHA256SUMS")} {
			if f, e := os.Stat(p); e == nil {
				if f.Size() > (maxInt-overhead)/3 {
					s.Error = "Manifest size overflow"
					return s
				}
				overhead += 3 * f.Size()
			}
		}
	}
	if s.Selected > maxInt-overhead {
		s.Error = "Export size overflow"
		return s
	}
	s.Required = s.Selected + overhead
	dir, e := exportDirectory(path, mode)
	if e != nil {
		s.Error = e.Error()
		return s
	}
	s.Capacity, e = capacity(dir)
	if e != nil || s.Capacity == nil {
		s.Error = "Destination capacity unavailable; check drive or path"
		return s
	}
	if fat32(dir) {
		if mode == "zip" {
			s.Error = "Export ZIP on exFAT or NTFS (FAT32 file limit)"
			return s
		}
		for _, j := range jobs {
			if mapStorage(j.Path).Bytes > 4294967295 {
				s.Error = "FAT32 cannot hold " + filepath.Base(j.Path)
				return s
			}
		}
	}
	if s.Capacity.Free < uint64(s.Required) {
		s.Error = fmt.Sprintf("Insufficient destination space: need approximately %d bytes for safe staging; %d bytes available", s.Required, s.Capacity.Free)
	}
	return s
}
