package main

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"math"
	"sort"
)

//go:embed regions/us-regions.json sources/*.xml web/*
var assets embed.FS

type Point [2]float64
type Feature struct {
	ID         string `json:"id"`
	Properties struct {
		Name string `json:"name"`
	} `json:"properties"`
	Geometry struct {
		Type        string      `json:"type"`
		Coordinates [][][]Point `json:"coordinates"`
	} `json:"geometry"`
}

// Coordinates: multipolygon -> polygon -> ring -> point.
type Collection struct {
	Features []Feature `json:"features"`
}

func regions() ([]Feature, error) {
	b, e := assets.ReadFile("regions/us-regions.json")
	if e != nil {
		return nil, e
	}
	var c Collection
	e = json.Unmarshal(b, &c)
	if e == nil && len(c.Features) != 52 {
		e = fmt.Errorf("expected 52 regions")
	}
	return c.Features, e
}
func validZoom(lo, hi int) error {
	if lo < 0 || hi < lo || hi > 44 {
		return fmt.Errorf("zoom must be 0–44 (VEIL world-pixel precision boundary)")
	}
	return nil
}
func xy(p Point, z int) Point {
	n := math.Ldexp(1, z)
	lat := math.Max(-85.05112878, math.Min(85.05112878, p[1]))
	return Point{math.Max(0, math.Min(n, (p[0]+180)*n/360)), math.Max(0, math.Min(n, (1-math.Asinh(math.Tan(lat*math.Pi/180))/math.Pi)*n/2))}
}
func bounds(f Feature) [4]float64 {
	b := [4]float64{180, 90, -180, -90}
	for _, p := range f.Geometry.Coordinates {
		for _, r := range p {
			for _, v := range r {
				b[0] = math.Min(b[0], v[0])
				b[1] = math.Min(b[1], v[1])
				b[2] = math.Max(b[2], v[0])
				b[3] = math.Max(b[3], v[1])
			}
		}
	}
	return b
}

type edge struct {
	a, b   Point
	lo, hi int64
	poly   int
}
type span struct{ lo, hi int64 }

func spans(ctx context.Context, f Feature, z int, start int64, emit func(y, lo, hi int64) error) error {
	n := int64(1) << z
	var edges []edge
	for pi, p := range f.Geometry.Coordinates {
		for _, r := range p {
			for i := 1; i < len(r); i++ {
				a, b := xy(r[i-1], z), xy(r[i], z)
				lo, hi := int64(math.Floor(math.Min(a[1], b[1]))), int64(math.Floor(math.Max(a[1], b[1])))
				if lo >= n {
					lo = n - 1
				}
				if hi >= n {
					hi = n - 1
				}
				if hi >= start {
					edges = append(edges, edge{a, b, lo, hi, pi})
				}
			}
		}
	}
	sort.Slice(edges, func(i, j int) bool { return edges[i].lo < edges[j].lo })
	active := []edge{}
	pos := 0
	for y := start; y < n; {
		if e := ctx.Err(); e != nil {
			return e
		}
		if len(active) == 0 && pos < len(edges) && y < edges[pos].lo {
			y = edges[pos].lo
		}
		for pos < len(edges) && edges[pos].lo <= y {
			active = append(active, edges[pos])
			pos++
		}
		keep := active[:0]
		xs := map[int][]float64{}
		runs := []span{}
		for _, e := range active {
			if e.hi < y {
				continue
			}
			keep = append(keep, e)
			a, b := e.a, e.b
			low, high := math.Min(a[1], b[1]), math.Max(a[1], b[1])
			if a[1] == b[1] {
				runs = append(runs, span{int64(math.Floor(math.Min(a[0], b[0]))), int64(math.Floor(math.Max(a[0], b[0])))})
			} else {
				at := func(v float64) float64 { return a[0] + (b[0]-a[0])*(v-a[1])/(b[1]-a[1]) }
				v0, v1 := math.Max(float64(y), low), math.Min(float64(y+1), high)
				if v0 <= v1 {
					p, q := at(v0), at(v1)
					runs = append(runs, span{int64(math.Floor(math.Min(p, q))), int64(math.Floor(math.Max(p, q)))})
				}
				c := float64(y) + .5
				if low <= c && c < high {
					xs[e.poly] = append(xs[e.poly], at(c))
				}
			}
		}
		active = keep
		for _, v := range xs {
			sort.Float64s(v)
			for i := 1; i < len(v); i += 2 {
				runs = append(runs, span{int64(math.Ceil(v[i-1] - .5)), int64(math.Floor(v[i] - .5))})
			}
		}
		sort.Slice(runs, func(i, j int) bool { return runs[i].lo < runs[j].lo })
		merged := []span{}
		for _, r := range runs {
			if r.lo < 0 {
				r.lo = 0
			}
			if r.hi >= n {
				r.hi = n - 1
			}
			if r.lo > r.hi {
				continue
			}
			if len(merged) > 0 && r.lo <= merged[len(merged)-1].hi+1 {
				if r.hi > merged[len(merged)-1].hi {
					merged[len(merged)-1].hi = r.hi
				}
			} else {
				merged = append(merged, r)
			}
		}
		for _, r := range merged {
			if e := emit(y, r.lo, r.hi); e != nil {
				return e
			}
		}
		if len(active) == 0 && pos == len(edges) {
			break
		}
		y++
	}
	return nil
}
func estimate(f Feature, lo, hi int) float64 { // exact at modest zooms; area-based approximation at high zooms
	total := 0.
	for z := lo; z <= hi; z++ {
		if z <= 13 {
			_ = spans(context.Background(), f, z, 0, func(_, a, b int64) error { total += float64(b - a + 1); return nil })
		} else {
			area, perim := 0., 0.
			for _, p := range f.Geometry.Coordinates {
				for ri, r := range p {
					a := 0.
					for i := 1; i < len(r); i++ {
						v, w := xy(r[i-1], z), xy(r[i], z)
						a += v[0]*w[1] - w[0]*v[1]
						perim += math.Abs(v[0]-w[0]) + math.Abs(v[1]-w[1])
					}
					if ri == 0 {
						area += math.Abs(a) / 2
					} else {
						area -= math.Abs(a) / 2
					}
				}
			}
			total += math.Max(0, area) + perim/2
		}
	}
	return total
}
