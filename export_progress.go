package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"
)

// Runtime-only progress: deliberately not part of the persisted r1 State schema.
type ExportProgress struct {
	Mode        string  `json:"mode"`
	Phase       string  `json:"phase"`
	Current     string  `json:"current"`
	Index       int     `json:"index"`
	Count       int     `json:"count"`
	Prepared    int64   `json:"prepared"`
	Copied      int64   `json:"copied"`
	Verified    int64   `json:"verified"`
	Total       int64   `json:"total"`
	Skipped     int64   `json:"skipped"`
	SkippedMaps int     `json:"skippedMaps"`
	StreamHash  bool    `json:"streamHash"`
	Elapsed     float64 `json:"elapsed"`
	Rate        float64 `json:"rate"`
	ETA         float64 `json:"eta"`
	CanCancel   bool    `json:"canCancel"`
}
type exportTracker struct {
	ctx                     context.Context
	app                     *App
	p                       ExportProgress
	start, last, phaseStart time.Time
	sources                 map[string]os.FileInfo
	guards                  []func()
}

func tracker(ts []*exportTracker) *exportTracker {
	if len(ts) > 0 {
		return ts[0]
	}
	return &exportTracker{ctx: context.Background(), start: time.Now()}
}
func (t *exportTracker) publish(force bool) {
	if t.app == nil {
		return
	}
	n := time.Now()
	if !force && n.Sub(t.last) < 150*time.Millisecond {
		return
	}
	t.last = n
	t.p.Elapsed = n.Sub(t.start).Seconds()
	t.p.Rate = 0
	t.p.ETA = -1
	// End-to-end average for the copy/verify work, excluding preparation.
	if t.p.Phase == "Copying" || t.p.Phase == "Verifying" {
		b := t.p.Copied + t.p.Verified
		dt := n.Sub(t.phaseStart).Seconds()
		if dt > 0 && b > 0 {
			t.p.Rate = float64(b) / dt
			t.p.ETA = float64(2*t.p.Total-b-t.p.Skipped) / t.p.Rate
			if t.p.ETA < 0 {
				t.p.ETA = 0
			}
		}
	}
	t.app.mu.Lock()
	if t.ctx.Err() != nil {
		t.p.CanCancel = false
	}
	t.app.exportProgress = t.p
	t.app.mu.Unlock()
}
func (t *exportTracker) phase(p string) {
	if (p == "Copying" || p == "Verifying") && t.phaseStart.IsZero() {
		t.phaseStart = time.Now()
	}
	t.p.Phase = p
	t.publish(true)
}
func (t *exportTracker) current(i int, name string) {
	t.p.Index = i
	t.p.Current = name
	t.publish(true)
}
func (t *exportTracker) check() error { return t.ctx.Err() }
func (t *exportTracker) beginCommit() error {
	if t.app != nil {
		t.app.mu.Lock()
		defer t.app.mu.Unlock()
	}
	if e := t.check(); e != nil {
		return e
	}
	t.p.CanCancel = false
	t.p.Phase = "Finalizing"
	if t.app != nil {
		t.app.exportProgress = t.p
	}
	return nil
}
func (t *exportTracker) transfer(w io.Writer, r io.Reader, kind string) (int64, error) {
	buf := make([]byte, 1024*1024)
	var n int64
	for {
		if e := t.check(); e != nil {
			return n, e
		}
		k, e := r.Read(buf)
		if k > 0 {
			m, er := w.Write(buf[:k])
			n += int64(m)
			switch kind {
			case "prepare":
				t.p.Prepared += int64(m)
			case "copy":
				t.p.Copied += int64(m)
			case "verify":
				t.p.Verified += int64(m)
			}
			t.publish(false)
			if er != nil {
				return n, er
			}
			if m != k {
				return n, io.ErrShortWrite
			}
		}
		if e == io.EOF {
			return n, t.check()
		}
		if e != nil {
			return n, e
		}
	}
}
func (t *exportTracker) init(jobs []Job) error {
	t.p.Count = len(jobs)
	t.p.CanCancel = true
	for _, j := range jobs {
		if e := t.check(); e != nil {
			return e
		}
		s, e := os.Stat(j.Path)
		if e != nil {
			return e
		}
		if s.Size() <= 0 || t.p.Total > int64(^uint64(0)>>1)/2-s.Size() {
			return fmt.Errorf("invalid export size")
		}
		t.p.Total += s.Size()
	}
	t.phase("Preparing")
	return nil
}
