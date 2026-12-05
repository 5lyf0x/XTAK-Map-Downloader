package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
)

func (t *exportTracker) releaseGuards() {
	for i := len(t.guards) - 1; i >= 0; i-- {
		t.guards[i]()
	}
	t.guards = nil
}

func (t *exportTracker) sourceStable(path string) error {
	if e := t.check(); e != nil {
		return e
	}
	if !t.p.StreamHash {
		return nil
	}
	before, ok := t.sources[path]
	if !ok || !stableFile(path, before) {
		return fmt.Errorf("source changed or is no longer finalized: %s", path)
	}
	return nil
}
func (t *exportTracker) skip(n int64) { t.p.Skipped += n; t.p.SkippedMaps++; t.publish(true) }

// Manifest is a candidate hint only. A source hash and full destination read-back
// are mandatory before skipping. Existing source identity/path must match.
func manifestCandidate(m Manifest, region string, v MapRecord) (MapRecord, bool) {
	for _, r := range m.Regions {
		if r.ID != region {
			continue
		}
		for _, o := range r.Maps {
			if o.ID == v.ID && o.File == v.File && o.Size == v.Size && len(o.SHA) == 64 {
				return o, true
			}
		}
	}
	return MapRecord{}, false
}
func hashForCandidate(t *exportTracker, src string, v *MapRecord) error {
	if e := t.sourceStable(src); e != nil {
		return e
	}
	if v.SHA != "" {
		return nil
	}
	f, e := os.Open(src)
	if e != nil {
		return e
	}
	defer f.Close()
	h := sha256.New()
	n, e := t.transfer(h, f, "prepare")
	if e != nil {
		return e
	}
	if n != v.Size {
		return fmt.Errorf("source size changed")
	}
	if e = t.sourceStable(src); e != nil {
		return e
	}
	v.SHA = fmt.Sprintf("%x", h.Sum(nil))
	return nil
}
func verifyUnchangedLocal(t *exportTracker, src, dst string, v *MapRecord, old MapRecord) (bool, error) {
	st, e := os.Stat(dst)
	if os.IsNotExist(e) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if !st.Mode().IsRegular() || st.Size() != v.Size {
		return false, nil
	}
	if e = cleanExisting(dst); e != nil {
		return false, e
	}
	if e = noSidecars(dst); e != nil {
		return false, e
	}
	if s, e := os.Stat(src); e == nil && os.SameFile(s, st) {
		return false, fmt.Errorf("destination is the source")
	}
	release, e := guardRead(dst)
	if e != nil {
		return false, e
	}
	retain := false
	defer func() {
		if !retain {
			release()
		}
	}()
	if e = hashForCandidate(t, src, v); e != nil {
		return false, e
	}
	if !strings.EqualFold(v.SHA, old.SHA) {
		return false, nil
	}
	t.phase("Verifying")
	f, e := os.Open(dst)
	if e != nil {
		return false, e
	}
	defer f.Close()
	h := sha256.New()
	n, e := t.transfer(h, f, "")
	if e != nil {
		return false, e
	}
	if !stableFile(dst, st) {
		return false, fmt.Errorf("destination changed during verification")
	}
	if n != v.Size || fmt.Sprintf("%x", h.Sum(nil)) != v.SHA {
		return false, nil
	}
	if e = t.sourceStable(src); e != nil {
		return false, e
	}
	t.p.Verified += n
	retain = true
	t.guards = append(t.guards, release)
	return true, nil
}
func verifyUnchangedPortable(s portableStore, t *exportTracker, folder, src string, v *MapRecord, old MapRecord) (bool, error) {
	obj, ok, e := child(s, folder, v.File)
	if e != nil {
		return false, e
	}
	if !ok || obj.Folder || obj.Size != uint64(v.Size) {
		return false, nil
	}
	if e = hashForCandidate(t, src, v); e != nil {
		return false, e
	}
	if !strings.EqualFold(v.SHA, old.SHA) {
		return false, nil
	}
	t.phase("Verifying")
	h := sha256.New()
	n, e := s.read(obj.ID, &boundedWriter{h, v.Size}, t, "")
	if e != nil {
		return false, e
	}
	if n != v.Size || fmt.Sprintf("%x", h.Sum(nil)) != v.SHA {
		return false, nil
	}
	if e = t.sourceStable(src); e != nil {
		return false, e
	}
	t.p.Verified += n
	return true, nil
}
