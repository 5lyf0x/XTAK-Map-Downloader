package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// WPD object IDs are session-dependent. Persist and resolve device + folder names,
// not transient object IDs. All mutation is scoped to the selected folder.
type PortableDevice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type PortableObject struct {
	ID, Name        string
	Folder, Storage bool
	Size            uint64
}
type PortablePath struct {
	Device string   `json:"device"`
	Parts  []string `json:"parts"`
}
type FolderListing struct {
	Folders   []string  `json:"folders"`
	Capacity  *Capacity `json:"capacity"`
	MaxObject uint64    `json:"maxObject,omitempty"`
}
type portableStore interface {
	list(string) ([]PortableObject, error)
	mkdir(string, string) (string, error)
	capacity(string) (*Capacity, uint64, error)
	put(string, string, io.Reader, int64, *exportTracker, string) (string, error)
	read(string, io.Writer, *exportTracker, string) (int64, error)
	rename(string, string) error
	remove(string) error
}

var portableMu sync.Mutex // WPD calls serialized; UI cannot race publishing.
func validFolderName(s string) bool {
	if s == "" || s != strings.TrimSpace(s) || len(s) > 240 || strings.HasSuffix(s, ".") || strings.ContainsAny(s, "\\/:*?\"<>|\x00") || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		if r < 32 {
			return false
		}
	}
	base := strings.ToUpper(strings.Split(s, ".")[0])
	if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" || (len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '0' && base[3] <= '9') {
		return false
	}
	return true
}
func parsePortablePath(s string) (PortablePath, error) {
	var p PortablePath
	if len(s) > 32768 || json.Unmarshal([]byte(s), &p) != nil || p.Device == "" || strings.ContainsRune(p.Device, 0) || len(p.Device) > 8192 || len(p.Parts) == 0 || len(p.Parts) > 64 {
		return p, fmt.Errorf("select an Android storage folder")
	}
	for _, v := range p.Parts {
		if !validFolderName(v) {
			return p, fmt.Errorf("invalid device folder name")
		}
	}
	return p, nil
}
func child(s portableStore, parent, name string) (PortableObject, bool, error) {
	xs, e := s.list(parent)
	if e != nil {
		return PortableObject{}, false, e
	}
	var out PortableObject
	found := false
	for _, x := range xs {
		if strings.EqualFold(x.Name, name) {
			if found {
				return out, false, fmt.Errorf("ambiguous device object %q", name)
			}
			out = x
			found = true
		}
	}
	return out, found, nil
}
func resolvePortable(s portableStore, p PortablePath) (folder, storage string, err error) {
	folder = "DEVICE"
	for i, n := range p.Parts {
		x, ok, e := child(s, folder, n)
		if e != nil {
			return "", "", e
		}
		if !ok || !x.Folder || (i == 0 && !x.Storage) {
			return "", "", fmt.Errorf("storage/folder unavailable: %s; reconnect and unlock device", n)
		}
		folder = x.ID
		if i == 0 {
			storage = folder
		}
	}
	return
}
func ensurePortableFolder(s portableStore, parent, name string) (string, error) {
	if !validFolderName(name) {
		return "", fmt.Errorf("invalid folder name")
	}
	x, ok, e := child(s, parent, name)
	if e != nil {
		return "", e
	}
	if ok {
		if !x.Folder {
			return "", fmt.Errorf("%s is not a folder", name)
		}
		return x.ID, nil
	}
	return s.mkdir(parent, name)
}
func portableBrowse(p PortablePath, name string) (r FolderListing, err error) {
	r.Folders = []string{}
	if p.Device == "" || len(p.Device) > 8192 || len(p.Parts) > 64 || strings.ContainsRune(p.Device, 0) {
		return r, fmt.Errorf("invalid device or folder path")
	}
	for _, part := range p.Parts {
		if !validFolderName(part) {
			return r, fmt.Errorf("invalid folder name")
		}
	}
	if !portableMu.TryLock() {
		return r, fmt.Errorf("Android device busy; retry shortly")
	}
	defer portableMu.Unlock()
	err = withPortable(p.Device, func(s portableStore) error {
		parent := "DEVICE"
		storage := ""
		if len(p.Parts) > 0 {
			var e error
			parent, storage, e = resolvePortable(s, p)
			if e != nil {
				return e
			}
		}
		if name != "" {
			if storage == "" || !validFolderName(name) {
				return fmt.Errorf("select a storage folder and enter a valid name")
			}
			if _, ok, e := child(s, parent, name); e != nil {
				return e
			} else if ok {
				return fmt.Errorf("folder already exists")
			}
			if _, e := s.mkdir(parent, name); e != nil {
				return e
			}
		}
		xs, e := s.list(parent)
		if e != nil {
			return e
		}
		for _, x := range xs {
			if x.Folder && (storage != "" || x.Storage) && validFolderName(x.Name) {
				r.Folders = append(r.Folders, x.Name)
			}
		}
		sort.Strings(r.Folders)
		if storage != "" {
			r.Capacity, r.MaxObject, _ = s.capacity(storage)
		}
		return nil
	})
	return
}
func localBrowse(path, name string) (FolderListing, error) {
	r := FolderListing{Folders: []string{}}
	if !filepath.IsAbs(path) {
		return r, fmt.Errorf("choose a drive or absolute folder")
	}
	if name != "" {
		if !validFolderName(name) {
			return r, fmt.Errorf("invalid folder name")
		}
		if e := os.Mkdir(filepath.Join(path, name), 0755); e != nil {
			return r, e
		}
	}
	xs, e := os.ReadDir(path)
	if e != nil {
		return r, e
	}
	for _, x := range xs {
		if x.IsDir() && validFolderName(x.Name()) {
			r.Folders = append(r.Folders, x.Name())
		}
	}
	r.Capacity, _ = diskCapacity(path)
	return r, nil
}
func exportRoot(path string) string {
	if strings.EqualFold(filepath.Base(filepath.Clean(path)), "XTAK-VEIL-MAPS") {
		return filepath.Clean(path)
	}
	return filepath.Join(path, "XTAK-VEIL-MAPS")
}
func estimatePortable(jobs []Job, path string) ExportSpace {
	r := ExportSpace{}
	p, e := parsePortablePath(path)
	if e != nil {
		r.Error = e.Error()
		return r
	}
	if len(jobs) == 0 {
		r.Error = "Select maps"
		return r
	}
	for _, j := range jobs {
		v := mapStorage(j.Path)
		if v.Status != "ok" || v.Bytes <= 0 || r.Selected > (1<<62)-v.Bytes {
			r.Error = "Map missing or invalid size"
			return r
		}
		r.Selected += v.Bytes
	}
	r.Required = r.Selected + 2*1024*1024 + int64(len(jobs))*65536
	if !portableMu.TryLock() {
		r.Error = "Android device busy; retry shortly"
		return r
	}
	defer portableMu.Unlock()
	e = withPortable(p.Device, func(s portableStore) error {
		_, storage, e := resolvePortable(s, p)
		if e != nil {
			return e
		}
		var max uint64
		r.Capacity, max, e = s.capacity(storage)
		if e != nil {
			return e
		}
		if max > 0 {
			for _, j := range jobs {
				if uint64(mapStorage(j.Path).Bytes) > max {
					return fmt.Errorf("device maximum object size exceeded: %s", j.Source.Name)
				}
			}
		}
		if r.Capacity != nil && r.Capacity.Free < uint64(r.Required) {
			return fmt.Errorf("insufficient device space for verified staging")
		}
		return nil
	})
	if e != nil {
		r.Error = e.Error()
	}
	return r
}
func estimateDestination(jobs []Job, path, mode string) ExportSpace {
	if mode == "mtp" {
		return estimatePortable(jobs, path)
	}
	return estimateExportSpace(jobs, path, mode, diskCapacity)
}

type boundedWriter struct {
	w    io.Writer
	left int64
}

func (b *boundedWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > b.left {
		return 0, fmt.Errorf("device object exceeds expected size")
	}
	n, e := b.w.Write(p)
	b.left -= int64(n)
	return n, e
}
func readPortableManifest(s portableStore, root string, t *exportTracker) (Manifest, error) {
	m := Manifest{1, "XTAK-VEIL-MAPS", now(), []RegionRecord{}}
	x, ok, e := child(s, root, "manifest.json")
	if e != nil || !ok {
		return m, e
	}
	if x.Folder || x.Size > 16*1024*1024 {
		return m, fmt.Errorf("invalid existing manifest")
	}
	var b bytes.Buffer
	if _, e = s.read(x.ID, &boundedWriter{&b, 16 * 1024 * 1024}, t, ""); e != nil {
		return m, e
	}
	if e = json.Unmarshal(b.Bytes(), &m); e != nil || m.Version != 1 || m.Type != "XTAK-VEIL-MAPS" {
		return m, fmt.Errorf("invalid existing manifest; choose another destination")
	}
	return m, nil
}
func mergePortableManifest(old, m Manifest) (Manifest, error) {
	seenR := map[string]bool{}
	seenID := map[string]bool{}
	for _, r := range old.Regions {
		if !validFolderName(r.Name) || safeName(r.Name) != r.Name || seenR[strings.ToLower(r.Name)] || seenID[r.ID] {
			return old, fmt.Errorf("invalid/duplicate existing region")
		}
		seenR[strings.ToLower(r.Name)] = true
		seenID[r.ID] = true
		files := map[string]bool{}
		ids := map[string]bool{}
		for _, v := range r.Maps {
			if !validFolderName(v.File) || safeName(v.File) != v.File || files[strings.ToLower(v.File)] || ids[v.ID] {
				return old, fmt.Errorf("invalid/duplicate existing map")
			}
			files[strings.ToLower(v.File)] = true
			ids[v.ID] = true
		}
	}
	for _, r := range m.Regions {
		found := false
		for i, o := range old.Regions {
			if (o.ID != r.ID && strings.EqualFold(o.Name, r.Name)) || (o.ID == r.ID && o.Name != r.Name) {
				return old, fmt.Errorf("region ID/name collision")
			}
			if o.ID != r.ID {
				continue
			}
			found = true
			for _, v := range r.Maps {
				matched := -1
				for k, u := range o.Maps {
					if u.ID == v.ID || strings.EqualFold(u.File, v.File) {
						if matched != -1 {
							return old, fmt.Errorf("map ID/file collision")
						}
						matched = k
					}
				}
				if matched >= 0 {
					o.Maps[matched] = v
				} else {
					o.Maps = append(o.Maps, v)
				}
			}
			old.Regions[i] = o
			break
		}
		if !found {
			old.Regions = append(old.Regions, r)
		}
	}
	old.Created = now()
	return old, nil
}

type stagedPortable struct {
	parent, name, temp, backup string
	old                        bool
	promoted, backed           bool
	sha                        string
}

func uniqueSuffix() string {
	var b [12]byte
	if _, e := rand.Read(b[:]); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b[:])
}
func stagePortable(s portableStore, parent, name string, r io.Reader, size int64, hash string, t *exportTracker, kind bool) (stagedPortable, error) {
	p := stagedPortable{parent: parent, name: name, temp: "xtak-stage-" + uniqueSuffix() + ".tmp", backup: "xtak-backup-" + uniqueSuffix() + "-" + name + ".bak"}
	if !validFolderName(p.backup) {
		p.backup = "xtak-backup-" + uniqueSuffix() + ".bak"
	}
	if !validFolderName(name) || size < 0 {
		return p, fmt.Errorf("invalid export object")
	}
	old, ok, e := child(s, parent, name)
	if e != nil {
		return p, e
	}
	if ok && old.Folder {
		return p, fmt.Errorf("destination is a folder: %s", name)
	}
	p.old = ok
	phase := ""
	if kind {
		phase = "copy"
		t.phase("Copying")
	}
	sourceHash := sha256.New()
	id, e := s.put(parent, p.temp, io.TeeReader(r, sourceHash), size, t, phase)
	if e != nil {
		_ = removePortableName(s, parent, p.temp)
		return p, e
	}
	p.sha = fmt.Sprintf("%x", sourceHash.Sum(nil))
	if hash != "" && p.sha != hash {
		_ = s.remove(id)
		return p, fmt.Errorf("source changed during device export: %s", name)
	}
	if kind {
		phase = "verify"
		t.phase("Verifying")
	}
	h := sha256.New()
	n, e := s.read(id, &boundedWriter{h, size}, t, phase)
	if e == nil && (n != size || fmt.Sprintf("%x", h.Sum(nil)) != p.sha) {
		e = fmt.Errorf("device read-back checksum mismatch: %s", name)
	}
	if e != nil {
		_ = s.remove(id)
		return p, e
	}
	return p, nil
}
func renamePortable(s portableStore, parent, from, to string) error {
	x, ok, e := child(s, parent, from)
	if e != nil {
		return e
	}
	if !ok || x.Folder {
		return fmt.Errorf("staged file missing: %s", from)
	}
	if _, ok, e := child(s, parent, to); e != nil {
		return e
	} else if ok {
		return fmt.Errorf("destination already exists: %s", to)
	}
	if e = s.rename(x.ID, to); e != nil {
		return e
	}
	renamed, ok, e := child(s, parent, to)
	if e != nil {
		return e
	}
	if !ok || renamed.Folder || (x.Size != 0 && renamed.Size != x.Size) {
		return fmt.Errorf("device did not confirm rename: %s", to)
	}
	if _, found, e := child(s, parent, from); e != nil {
		return e
	} else if found {
		return fmt.Errorf("device retained original name: %s", from)
	}
	return nil
}
func removePortableName(s portableStore, parent, name string) error {
	x, ok, e := child(s, parent, name)
	if e != nil {
		return e
	}
	if !ok {
		return nil
	}
	if x.Folder {
		return fmt.Errorf("refusing to remove folder")
	}
	if e = s.remove(x.ID); e != nil {
		return e
	}
	if _, found, e := child(s, parent, name); e != nil {
		return e
	} else if found {
		return fmt.Errorf("device did not remove %s", name)
	}
	return nil
}

// Stage all data and metadata before touching any previous published file. WPD has
// no transaction; rollback on error is best effort. Never delete the old backup
// on a failed commit. Read-back of each staged object is mandatory.
func writePortableStore(s portableStore, p PortablePath, m Manifest, paths map[string]string, t *exportTracker) (err error) {
	parent, storage, e := resolvePortable(s, p)
	if e != nil {
		return e
	}
	cap, max, e := s.capacity(storage)
	if e != nil {
		return e
	}
	var needed uint64 = 2 * 1024 * 1024
	for _, r := range m.Regions {
		for _, v := range r.Maps {
			if v.Size <= 0 || (max > 0 && uint64(v.Size) > max) || uint64(v.Size) > ^uint64(0)-needed-65536 {
				return fmt.Errorf("invalid or oversized device payload: %s", v.Name)
			}
			needed += uint64(v.Size) + 65536
		}
	}
	if cap != nil && cap.Free < needed {
		return fmt.Errorf("insufficient device space for verified staging")
	}
	root := parent
	if !strings.EqualFold(p.Parts[len(p.Parts)-1], "XTAK-VEIL-MAPS") {
		root, e = ensurePortableFolder(s, parent, "XTAK-VEIL-MAPS")
		if e != nil {
			return e
		}
	}
	// A backup from an interrupted publication must not be overwritten or ignored.
	if e = checkPortableBackups(s, root); e != nil {
		return e
	}
	regions, e := s.list(root)
	if e != nil {
		return e
	}
	for _, r := range regions {
		if r.Folder {
			if e = checkPortableBackups(s, r.ID); e != nil {
				return e
			}
		}
	}
	old, e := readPortableManifest(s, root, t)
	if e != nil {
		return e
	}
	var oldForMerge Manifest
	if e = json.Unmarshal(jsonBytes(old), &oldForMerge); e != nil {
		return e
	}
	merged, e := mergePortableManifest(oldForMerge, m)
	if e != nil {
		return e
	}
	staged := []stagedPortable{}
	commit := false
	defer func() {
		if err != nil && !commit {
			for _, v := range staged {
				_ = removePortableName(s, v.parent, v.temp)
			}
		}
	}()
	index := 0
	for ri := range m.Regions {
		r := &m.Regions[ri]
		folder, e := ensurePortableFolder(s, root, r.Name)
		if e != nil {
			return e
		}
		for vi := range r.Maps {
			v := &r.Maps[vi]
			index++
			t.current(index, r.Name+" / "+v.Name)
			src := paths[r.Name+"/"+v.File]
			if e = t.sourceStable(src); e != nil {
				return e
			}
			if t.p.StreamHash {
				if match, ok := manifestCandidate(old, r.ID, *v); ok {
					skip, er := verifyUnchangedPortable(s, t, folder, src, v, match)
					if er != nil {
						return er
					}
					if skip {
						t.skip(v.Size)
						continue
					}
				}
			}
			f, e := os.Open(src)
			if e != nil {
				return e
			}
			x, e := stagePortable(s, folder, v.File, f, v.Size, v.SHA, t, true)
			f.Close()
			if e != nil {
				return e
			}
			staged = append(staged, x)
			if e = t.sourceStable(src); e != nil {
				return e
			}
			v.SHA = x.sha
		}
	}
	// Rebuild metadata after streaming hashes have been finalized.
	merged, e = mergePortableManifest(merged, m)
	if e != nil {
		return e
	}
	addMeta := func(parent, name string, b []byte) error {
		x, e := stagePortable(s, parent, name, bytes.NewReader(b), int64(len(b)), fmt.Sprintf("%x", sha256.Sum256(b)), t, false)
		if e == nil {
			staged = append(staged, x)
		}
		return e
	}
	for _, r := range merged.Regions {
		selected := false
		for _, v := range m.Regions {
			if v.ID == r.ID {
				selected = true
				break
			}
		}
		if !selected {
			continue
		}
		folder, e := ensurePortableFolder(s, root, r.Name)
		if e != nil {
			return e
		}
		if e = addMeta(folder, "manifest.json", jsonBytes(r)); e != nil {
			return e
		}
	}
	if e = addMeta(root, "SHA256SUMS", checksumText(merged)); e != nil {
		return e
	}
	if e = addMeta(root, "manifest.json", jsonBytes(merged)); e != nil {
		return e
	}
	// Prove rename support on a disposable staged object before touching any prior published file.
	if len(staged) > 0 {
		v := &staged[0]
		probe := "xtak-probe-" + uniqueSuffix() + ".tmp"
		if e = renamePortable(s, v.parent, v.temp, probe); e != nil {
			return fmt.Errorf("device does not support verified rename; no published file replaced: %w", e)
		}
		v.temp = probe
	}
	if e = t.beginCommit(); e != nil {
		return e
	}
	commit = true
	for i := range staged {
		v := &staged[i]
		if v.old {
			if e = renamePortable(s, v.parent, v.name, v.backup); e != nil {
				break
			}
			v.backed = true
		}
		if e = renamePortable(s, v.parent, v.temp, v.name); e != nil {
			break
		}
		v.promoted = true
	}
	if e != nil {
		for i := len(staged) - 1; i >= 0; i-- {
			v := staged[i]
			if v.promoted {
				_ = renamePortable(s, v.parent, v.name, v.temp)
			}
			if v.backed {
				_ = renamePortable(s, v.parent, v.backup, v.name)
			}
		}
		return fmt.Errorf("device finalization failed: %w; previous backups/staging may remain; reconnect and inspect before retrying", e)
	}
	for _, v := range staged {
		if v.backed {
			if e = removePortableName(s, v.parent, v.backup); e != nil {
				return fmt.Errorf("maps published, but backup cleanup failed: %w; inspect device", e)
			}
		}
	}
	return nil
}
func writePortable(path string, m Manifest, paths map[string]string, t *exportTracker) error {
	p, e := parsePortablePath(path)
	if e != nil {
		return e
	}
	portableMu.Lock()
	defer portableMu.Unlock()
	return withPortable(p.Device, func(s portableStore) error { return writePortableStore(s, p, m, paths, t) })
}

// Separate profile file; no change to persisted download state schema.
func (a *App) readDestinations() map[string][]string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.readDestinationsLocked()
}
func (a *App) readDestinationsLocked() map[string][]string {
	m := map[string][]string{}
	b, e := os.ReadFile(filepath.Join(a.dir, "portable-destinations.json"))
	if e == nil && len(b) < 1024*1024 {
		_ = json.Unmarshal(b, &m)
	}
	if m == nil {
		m = map[string][]string{}
	}
	return m
}
func (a *App) rememberDestination(p PortablePath) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.exporting {
		return fmt.Errorf("export running")
	}
	m := a.readDestinationsLocked()
	if _, ok := m[p.Device]; !ok && len(m) >= 128 {
		return fmt.Errorf("remembered destination limit reached")
	}
	m[p.Device] = append([]string{}, p.Parts...)
	b, e := json.Marshal(m)
	if e != nil {
		return e
	}
	return atomicWrite(filepath.Join(a.dir, "portable-destinations.json"), b)
}

func checkPortableBackups(s portableStore, parent string) error {
	xs, e := s.list(parent)
	if e != nil {
		return e
	}
	for _, x := range xs {
		if !x.Folder && strings.HasPrefix(x.Name, "xtak-backup-") && strings.HasSuffix(x.Name, ".bak") {
			return fmt.Errorf("previous interrupted export backup found: %s; inspect and recover the previous package before retrying", x.Name)
		}
	}
	return nil
}
