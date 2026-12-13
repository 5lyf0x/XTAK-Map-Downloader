package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorkerLimitsR12(t *testing.T) {
	s := Source{Name: "fixture", URL: "http://127.0.0.1/{z}/{x}/{y}", Min: 0, Max: 16, Scheme: "xyz", Format: "png"}
	for _, n := range []int{0, 1, 4, 32, 64, 96, 128, 129} {
		s.Workers = n
		got, err := validateSource(s)
		if n > 128 {
			if err == nil {
				t.Fatal("accepted 129")
			}
			continue
		}
		want := n
		if n == 0 {
			want = 4
		}
		if err != nil || got.Workers != want {
			t.Fatalf("%d: %v %v", n, got.Workers, err)
		}
	}
}
func TestWorker128ConcurrentR12(t *testing.T) {
	tile := pngFixture(t)
	var active, peak atomic.Int32
	gate := make(chan struct{})
	reached := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := active.Add(1)
		defer active.Add(-1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		if n == 128 {
			select {
			case reached <- struct{}{}:
			default:
			}
		}
		select {
		case <-gate:
			w.Write(tile)
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	ts := make([]Tile, 128)
	for i := range ts {
		ts[i] = Tile{8, int64(i), 1}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	done := make(chan []Result, 1)
	go func() {
		done <- batchFetch(ctx, Source{URL: srv.URL + "/{z}/{x}/{y}", Scheme: "xyz", Format: "png", Workers: 128}, ts)
	}()
	select {
	case <-reached:
		close(gate)
	case <-ctx.Done():
		close(gate)
		<-done
		t.Fatalf("peak concurrency %d", peak.Load())
	}
	rs := <-done
	if peak.Load() != 128 {
		t.Fatalf("peak %d", peak.Load())
	}
	for i, r := range rs {
		if r.Err != nil || r.Tile != ts[i] || len(r.Data) == 0 {
			t.Fatalf("tile %d: %v", i, r.Err)
		}
	}
}
func TestWorkerCancellationAndThrottleR12(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(429)
	}))
	defer srv.Close()
	ts := make([]Tile, 256)
	for i := range ts {
		ts[i] = Tile{9, int64(i), 0}
	}
	s := Source{URL: srv.URL + "/{z}/{x}/{y}", Scheme: "xyz", Format: "png", Workers: 128}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	before := requests.Load()
	results := batchFetch(ctx, s, ts)
	for _, r := range results {
		if !errors.Is(r.Err, context.Canceled) {
			t.Fatal(r.Err)
		}
	}
	if requests.Load() != before {
		t.Fatal("request after cancellation")
	}
	results = batchFetch(context.Background(), s, ts)
	found := false
	for i, r := range results {
		if errors.Is(r.Err, errPause) {
			found = true
		}
		if r.Err == nil || r.Tile != ts[i] {
			t.Fatalf("bad result %d", i)
		}
	}
	if !found || requests.Load() > 128 {
		t.Fatalf("pause missing or excessive requests: %v %d", found, requests.Load())
	}

}
