package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const libraryMarker = ".xtak-library-id"

type MoveProgress struct {
	Phase     string  `json:"phase"`
	Message   string  `json:"message"`
	Current   string  `json:"current"`
	Count     int     `json:"count"`
	Index     int     `json:"index"`
	Total     int64   `json:"total"`
	Copied    int64   `json:"copied"`
	Verified  int64   `json:"verified"`
	Elapsed   float64 `json:"elapsed"`
	Rate      float64 `json:"rate"`
	ETA       float64 `json:"eta"`
	CanCancel bool    `json:"canCancel"`
}
type moveEntry struct {
	ID, Relative string
	Size         int64
	Missing      bool
	Hash         string
}
type moveJournal struct {
	Old, New, Phase, LibraryID, OldID string
	Keep                              bool
	Entries                           []moveEntry
}
type movePlan struct {
	Count        int       `json:"count"`
	Bytes        int64     `json:"bytes"`
	Required     int64     `json:"required"`
	Capacity     *Capacity `json:"capacity"`
	Unregistered []string  `json:"unregistered"`
	Error        string    `json:"error"`
}

func randomLibraryID() (string, error) {
	var b [16]byte
	_, e := rand.Read(b[:])
	return hex.EncodeToString(b[:]), e
}
func markerAt(p string) (string, error) {
	b, e := os.ReadFile(filepath.Join(p, libraryMarker))
	if e != nil {
		return "", e
	}
	id := strings.TrimSpace(string(b))
	if len(id) != 32 {
		return "", fmt.Errorf("invalid library marker")
	}
	if _, e = hex.DecodeString(id); e != nil {
		return "", e
	}
	return id, nil
}
func exclusiveText(path, value string) error {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	_, e = f.WriteString(value)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		_ = os.Remove(path)
	}
	return e
}
func (a *App) libraryError() error { // call under a.mu, except during startup
	s, e := os.Stat(a.state.Library)
	if e != nil || !s.IsDir() {
		return fmt.Errorf("map library unavailable: %s", a.state.Library)
	}
	if a.libraryID == "" {
		return fmt.Errorf("library identity not established; locate the original library")
	}
	id, e := markerAt(a.state.Library)
	if e != nil || id != a.libraryID {
		return fmt.Errorf("library identity missing or changed: %s", a.state.Library)
	}
	return nil
}
func (a *App) initLibrary(fresh bool) error {
	b, e := os.ReadFile(filepath.Join(a.dir, "library-id"))
	if e == nil {
		a.libraryID = strings.TrimSpace(string(b))
	} else if !os.IsNotExist(e) {
		return e
	}
	if a.state.LibraryID != "" {
		a.libraryID = a.state.LibraryID
	}
	if fresh {
		if e = os.MkdirAll(a.state.Library, 0755); e != nil {
			return e
		}
	}
	if a.libraryID == "" { // legacy profile: do not create a missing root or adopt an empty replacement for registered maps
		if st, e := os.Stat(a.state.Library); e == nil && st.IsDir() {
			if _, e = libraryEntries(a.state.Library, a.state.Jobs, false); e == nil {
				if e = a.adoptLibrary(a.state.Library); e != nil {
					return e
				}
			}
		}
	}
	return a.recoverMove()
}
func (a *App) adoptLibrary(root string) error {
	id, e := markerAt(root)
	if os.IsNotExist(e) {
		id, e = randomLibraryID()
		if e == nil {
			e = exclusiveText(filepath.Join(root, libraryMarker), id)
		}
	}
	if e != nil {
		return e
	}
	if a.libraryID != "" && id != a.libraryID {
		return fmt.Errorf("not the original library")
	}
	if e = atomicWrite(filepath.Join(a.dir, "library-id"), []byte(id)); e != nil {
		return e
	}
	a.libraryID = id
	return nil
}
func (a *App) journalPath() string { return filepath.Join(a.dir, "library-move.json") }
func (a *App) writeMove(j moveJournal) error {
	b, e := json.MarshalIndent(j, "", "  ")
	if e != nil {
		return e
	}
	return atomicWrite(a.journalPath(), b)
}
func (a *App) recoverMove() error {
	b, e := os.ReadFile(a.journalPath())
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	var j moveJournal
	if e = json.Unmarshal(b, &j); e != nil {
		return fmt.Errorf("invalid move journal: %w", e)
	}
	// The atomically replaced profile is authoritative. Never delete files during
	// restart recovery: either copy might be needed, or have changed externally.
	if samePath(a.state.Library, j.New) {
		a.moveProgress = MoveProgress{Phase: "Recovered", Message: "Profile already switched to the new library. Any remaining originals were retained; inspect " + j.Old}
	} else if samePath(a.state.Library, j.Old) {
		a.moveProgress = MoveProgress{Phase: "Recovered", Message: "Original library retained. Interrupted destination may contain partial copies: " + j.New + ". Use a different empty folder or inspect these files before retrying."}
	} else {
		return fmt.Errorf("move journal does not match current profile; preserve both libraries and inspect %s", a.journalPath())
	}
	// Keep the journal until an explicit subsequent move or relink; it is useful for recovery.
	return nil
}
func relativeInside(root, path string) (string, error) {
	r, e := filepath.Rel(root, path)
	if e != nil || r == "." || r == ".." || strings.HasPrefix(r, ".."+string(os.PathSeparator)) || filepath.IsAbs(r) {
		return "", fmt.Errorf("path outside library: %s", path)
	}
	return r, nil
}
func cleanExisting(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("absolute path required")
	}
	p, e := filepath.EvalSymlinks(path)
	if e != nil {
		return e
	}
	if !samePath(p, path) {
		return fmt.Errorf("symbolic link or junction not supported: %s", path)
	}
	return nil
}
func disjoint(a, b string) bool {
	if samePath(a, b) {
		return false
	}
	_, e1 := relativeInside(a, b)
	_, e2 := relativeInside(b, a)
	return e1 != nil && e2 != nil
}
func noSidecars(p string) error {
	for _, s := range []string{"-wal", "-shm", "-journal"} {
		if _, e := os.Lstat(p + s); e == nil {
			return fmt.Errorf("unresolved SQLite sidecar: %s", p+s)
		} else if !os.IsNotExist(e) {
			return e
		}
	}
	return nil
}
func libraryEntries(root string, jobs []*Job, strict bool) ([]moveEntry, error) {
	if e := cleanExisting(root); e != nil {
		return nil, e
	}
	var entries []moveEntry
	seen := map[string]bool{}
	for _, j := range jobs {
		rel, e := relativeInside(root, j.Path)
		if e != nil {
			return nil, e
		}
		k := strings.ToLower(rel)
		if seen[k] {
			return nil, fmt.Errorf("duplicate registered path: %s", rel)
		}
		seen[k] = true
		m := moveEntry{ID: j.ID, Relative: rel}
		s, e := os.Lstat(j.Path)
		if os.IsNotExist(e) && j.Done == 0 && j.Status == "Queued" && j.Failed == 0 && j.Missing == 0 {
			m.Missing = true
			entries = append(entries, m)
			continue
		}
		if e != nil {
			return nil, fmt.Errorf("registered map unavailable: %s: %w", j.Path, e)
		}
		if !s.Mode().IsRegular() {
			return nil, fmt.Errorf("not a regular map file: %s", j.Path)
		}
		if e = cleanExisting(j.Path); e != nil {
			return nil, e
		}
		if strict {
			if e = noSidecars(j.Path); e != nil {
				return nil, e
			}
		}
		m.Size = s.Size()
		entries = append(entries, m)
	}
	return entries, nil
}
func (a *App) planMove(dest string, strict bool) (movePlan, []moveEntry, error) {
	p := movePlan{}
	if e := a.libraryError(); e != nil {
		return p, nil, e
	}
	dest = filepath.Clean(dest)
	if e := cleanExisting(dest); e != nil {
		return p, nil, e
	}
	if !disjoint(a.state.Library, dest) || !disjoint(a.dir, dest) {
		return p, nil, fmt.Errorf("destination must be separate from current library and profile")
	}
	st, e := os.Stat(dest)
	if e != nil || !st.IsDir() {
		return p, nil, fmt.Errorf("select an existing destination folder")
	}
	xs, e := os.ReadDir(dest)
	if e != nil {
		return p, nil, e
	}
	if len(xs) != 0 {
		return p, nil, fmt.Errorf("select an empty destination folder to avoid overwriting files")
	}
	entries, e := libraryEntries(a.state.Library, a.state.Jobs, strict)
	if e != nil {
		return p, nil, e
	}
	p.Count = len(entries)
	tracked := map[string]bool{}
	for _, m := range entries {
		if m.Size < 0 || p.Bytes > (1<<62)-m.Size {
			return p, nil, fmt.Errorf("invalid library size")
		}
		p.Bytes += m.Size
		tracked[strings.ToLower(m.Relative)] = true
		if fat32(dest) && m.Size >= 1<<32 {
			return p, nil, fmt.Errorf("FAT32 cannot store %s", m.Relative)
		}
	}
	p.Required = p.Bytes + 2*1024*1024 + int64(len(entries))*65536
	p.Capacity, e = diskCapacity(dest)
	if e != nil {
		return p, nil, e
	}
	if p.Capacity.Free < uint64(p.Required) {
		return p, nil, fmt.Errorf("insufficient destination space")
	}
	// Report unregistered MBTiles; never move/delete them. Limit the list to 100.
	_ = filepath.WalkDir(a.state.Library, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() && strings.EqualFold(filepath.Ext(path), ".mbtiles") {
			rel, _ := filepath.Rel(a.state.Library, path)
			if !tracked[strings.ToLower(rel)] && len(p.Unregistered) < 100 {
				p.Unregistered = append(p.Unregistered, rel)
			}
		}
		return nil
	})
	return p, entries, nil
}
func checkSQLite(path string) error {
	if e := noSidecars(path); e != nil {
		return e
	}
	d, e := openDB(path, true)
	if e != nil {
		return e
	}
	defer d.close()
	if e = d.exec("PRAGMA trusted_schema=OFF; PRAGMA query_only=ON"); e != nil {
		return e
	}
	v, e := d.scalar("PRAGMA quick_check")
	if e != nil || v != "ok" {
		return fmt.Errorf("SQLite integrity check failed for %s: %s %v", path, v, e)
	}
	return nil
}
func (a *App) startMove(dest string, keep bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.migrating || a.exporting || a.stopping {
		return fmt.Errorf("another operation is running")
	}
	// Active database may have a journal during this preliminary check. Recheck once drained.
	if _, _, e := a.planMove(dest, false); e != nil {
		return e
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.migrating = true
	a.moveCancel = cancel
	a.moveProgress = MoveProgress{Phase: "Preparing", Message: "Pausing downloads and closing databases", CanCancel: true, ETA: -1}
	if a.cancel != nil {
		a.migrationPaused = a.active
		a.cancel()
	}
	go a.executeMove(ctx, filepath.Clean(dest), keep)
	return nil
}
func (a *App) executeMove(ctx context.Context, dest string, keep bool) {
	start := time.Now()
	p := MoveProgress{Phase: "Preparing", CanCancel: true, ETA: -1}
	committed := false
	var owned []string
	var j moveJournal
	publish := func() {
		p.Elapsed = time.Since(start).Seconds()
		if p.Elapsed > 0 && p.Copied+p.Verified > 0 {
			p.Rate = float64(p.Copied+p.Verified) / p.Elapsed
			p.ETA = float64(2*p.Total-p.Copied-p.Verified) / p.Rate
		}
		a.mu.Lock()
		if ctx.Err() != nil {
			p.CanCancel = false
		}
		a.moveProgress = p
		a.mu.Unlock()
	}
	run := func() error {
		for {
			a.mu.Lock()
			busy := a.active != ""
			a.mu.Unlock()
			if !busy {
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		a.mu.Lock()
		plan, entries, e := a.planMove(dest, true)
		j = moveJournal{Old: a.state.Library, New: dest, Phase: "Copying", OldID: a.libraryID, Keep: keep, Entries: entries}
		a.mu.Unlock()
		if e != nil {
			return e
		}
		j.LibraryID, e = randomLibraryID()
		if e != nil {
			return e
		}
		p.Total = plan.Bytes
		p.Count = plan.Count
		p.Phase = "Copying"
		p.Message = "Copying and verifying registered maps"
		publish()
		if e = a.writeMove(j); e != nil {
			return e
		}
		// Reserve a fresh destination using an exclusive identity marker. Never overwrite files.
		if e = exclusiveText(filepath.Join(dest, libraryMarker), j.LibraryID); e != nil {
			return e
		}
		owned = append(owned, filepath.Join(dest, libraryMarker))
		last := time.Time{}
		transfer := func(w io.Writer, r io.Reader, counter *int64) (int64, error) {
			buf := make([]byte, 1024*1024)
			var n int64
			for {
				if e := ctx.Err(); e != nil {
					return n, e
				}
				k, er := r.Read(buf)
				if k > 0 {
					m, e := w.Write(buf[:k])
					n += int64(m)
					*counter += int64(m)
					if time.Since(last) > 150*time.Millisecond {
						publish()
						last = time.Now()
					}
					if e != nil {
						return n, e
					}
					if m != k {
						return n, io.ErrShortWrite
					}
				}
				if er == io.EOF {
					return n, nil
				}
				if er != nil {
					return n, er
				}
			}
		}
		for i := range j.Entries {
			m := &j.Entries[i]
			if e = ctx.Err(); e != nil {
				return e
			}
			p.Index = i + 1
			p.Current = m.Relative
			publish()
			if m.Missing {
				continue
			}
			src := filepath.Join(j.Old, m.Relative)
			dst := filepath.Join(dest, m.Relative)
			if e = checkSQLite(src); e != nil {
				return e
			}
			if e = os.MkdirAll(filepath.Dir(dst), 0755); e != nil {
				return e
			}
			if e = cleanExisting(filepath.Dir(dst)); e != nil {
				return e
			}
			in, e := os.Open(src)
			if e != nil {
				return e
			}
			out, e := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if e != nil {
				in.Close()
				return e
			}
			owned = append(owned, dst)
			h := sha256.New()
			n, e := transfer(io.MultiWriter(out, h), in, &p.Copied)
			in.Close()
			if e == nil {
				e = out.Sync()
			}
			ce := out.Close()
			if e == nil {
				e = ce
			}
			if e != nil {
				return e
			}
			if n != m.Size {
				return fmt.Errorf("source size changed: %s", m.Relative)
			}
			m.Hash = hex.EncodeToString(h.Sum(nil))
			p.Phase = "Verifying"
			publish()
			in, e = os.Open(dst)
			if e != nil {
				return e
			}
			h.Reset()
			n, e = transfer(h, in, &p.Verified)
			in.Close()
			if e != nil {
				return e
			}
			if n != m.Size || hex.EncodeToString(h.Sum(nil)) != m.Hash {
				return fmt.Errorf("copy verification failed: %s", m.Relative)
			}
			if e = checkSQLite(dst); e != nil {
				return e
			}
			p.Phase = "Copying"
			if e = a.writeMove(j); e != nil {
				return e
			}
		}
		a.mu.Lock()
		if e = ctx.Err(); e != nil {
			a.mu.Unlock()
			return e
		}
		p.CanCancel = false
		p.Phase = "Finalizing"
		p.Message = "Committing verified library location"
		a.moveProgress = p
		if id, e := markerAt(dest); e != nil || id != j.LibraryID {
			a.mu.Unlock()
			return fmt.Errorf("destination disconnected or replaced")
		}
		if e = a.libraryError(); e != nil {
			a.mu.Unlock()
			return e
		}
		j.Phase = "Verified"
		if e = a.writeMove(j); e != nil {
			a.mu.Unlock()
			return e
		}
		old := a.state.Library
		oldStateID := a.state.LibraryID
		a.state.LibraryID = j.LibraryID
		a.libraryID = j.LibraryID
		a.state.Library = dest
		for _, m := range j.Entries {
			a.job(m.ID).Path = filepath.Join(dest, m.Relative)
		}
		if e = a.save(); e != nil {
			a.state.Library = old
			a.state.LibraryID = oldStateID
			a.libraryID = j.OldID
			for _, m := range j.Entries {
				a.job(m.ID).Path = filepath.Join(old, m.Relative)
			}
			a.mu.Unlock()
			return e
		}
		committed = true
		a.mu.Unlock()
		j.Phase = "Committed"
		if e = a.writeMove(j); e != nil {
			return fmt.Errorf("library switched; originals retained because journal update failed: %w", e)
		}
		if !keep {
			p.Phase = "Cleaning"
			p.Message = "Removing verified originals"
			publish()
			for _, m := range j.Entries {
				if m.Missing {
					continue
				}
				src := filepath.Join(j.Old, m.Relative)
				dst := filepath.Join(dest, m.Relative)
				if id, e := markerAt(dest); e != nil || id != j.LibraryID {
					return fmt.Errorf("new drive unavailable; remaining originals retained")
				}
				if id, e := markerAt(j.Old); e != nil || id != j.OldID {
					return fmt.Errorf("original drive unavailable or changed; remaining originals retained")
				}
				if e = cleanExisting(src); e != nil {
					return e
				}
				if e = noSidecars(src); e != nil {
					return e
				}
				if e = checkSQLite(dst); e != nil {
					return e
				}
				dh, dn, de := hashFile(dst)
				if de != nil || dn != m.Size || dh != m.Hash {
					return fmt.Errorf("destination changed; original retained: %s", src)
				}
				h, n, e := hashFile(src)
				if e != nil || n != m.Size || h != m.Hash {
					return fmt.Errorf("original changed; retained %s", src)
				}
				if id, e := markerAt(dest); e != nil || id != j.LibraryID {
					return fmt.Errorf("destination no longer available; original retained")
				}
				if id, e := markerAt(j.Old); e != nil || id != j.OldID {
					return fmt.Errorf("original drive changed")
				}
				if e = os.Remove(src); e != nil {
					return fmt.Errorf("library switched; could not remove %s: %w", src, e)
				}
			}
		}
		return os.Remove(a.journalPath())
	}
	e := run()
	if e != nil && !committed { // Deliberately retain incomplete copies if device disappeared or process crashed. Never delete originals.
		if id, er := markerAt(dest); er == nil && id == j.LibraryID {
			for i := len(owned) - 1; i >= 0; i-- {
				_ = os.Remove(owned[i])
			}
		}
	}
	p.CanCancel = false
	p.Elapsed = time.Since(start).Seconds()
	p.Rate = 0
	p.ETA = -1
	p.Current = ""
	if e == nil {
		p.Phase = "Complete"
		p.Message = "Library moved to " + dest
		if keep {
			p.Message += "; original files retained"
		}
	} else if committed {
		p.Phase = "Complete with warning"
		p.Message = "New library active; remaining originals retained: " + e.Error()
	} else if ctx.Err() != nil {
		p.Phase = "Cancelled"
		p.Message = "Original library retained; check destination for leftover copies."
	} else {
		p.Phase = "Failed"
		p.Message = "Original library retained: " + e.Error()
	}
	a.mu.Lock()
	a.migrating = false
	a.moveCancel = nil
	a.moveProgress = p
	a.mu.Unlock()
	a.notify()
}
func hashFile(path string) (string, int64, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", 0, e
	}
	defer f.Close()
	h := sha256.New()
	n, e := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, e
}
func (a *App) relinkLibrary(dest string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.migrating || a.exporting || a.active != "" {
		return fmt.Errorf("pause active work first")
	}
	if a.libraryError() == nil {
		return fmt.Errorf("current library is available; use Move Map Library instead")
	}
	dest = filepath.Clean(dest)
	if e := cleanExisting(dest); e != nil {
		return e
	}
	if !disjoint(a.dir, dest) {
		return fmt.Errorf("invalid library path")
	}
	if a.libraryID != "" {
		id, e := markerAt(dest)
		if e != nil || id != a.libraryID {
			return fmt.Errorf("selected folder is not the original library")
		}
	}
	old := a.state.Library
	copies := make([]*Job, 0, len(a.state.Jobs))
	for _, j := range a.state.Jobs {
		r, e := relativeInside(old, j.Path)
		if e != nil {
			return e
		}
		v := *j
		v.Path = filepath.Join(dest, r)
		copies = append(copies, &v)
	}
	entries, e := libraryEntries(dest, copies, true)
	if e != nil {
		return e
	}
	for _, m := range entries {
		if !m.Missing {
			if e = checkSQLite(filepath.Join(dest, m.Relative)); e != nil {
				return e
			}
		}
	}
	if e = a.adoptLibrary(dest); e != nil {
		return e
	}
	a.state.Library = dest
	oldJobs := a.state.Jobs
	a.state.Jobs = copies
	if e = a.save(); e != nil {
		a.state.Library = old
		a.state.Jobs = oldJobs
		return e
	}
	a.moveProgress = MoveProgress{Phase: "Complete", Message: "Library relinked to " + dest}
	_ = os.Remove(a.journalPath())
	a.notify()
	return nil
}

// Removable media can disappear while the download loop is blocked on I/O.
func (a *App) monitorLibrary() {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-a.closed:
			return
		case <-t.C:
			a.mu.Lock()
			if a.stopping {
				a.mu.Unlock()
				return
			}
			if a.libraryError() != nil && a.cancel != nil {
				a.cancel()
			}
			a.mu.Unlock()
		}
	}
}
