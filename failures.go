package main

import (
	"fmt"
	"strconv"
)

const failurePageSize = 100

type FailureRow struct {
	Tile
	Kind     string `json:"kind"`
	Reason   string `json:"reason"`
	Attempts int64  `json:"attempts"`
	Last     string `json:"lastFailure"`
}
type FailurePage struct {
	Rows   []FailureRow `json:"rows"`
	Total  int64        `json:"total"`
	Offset int          `json:"offset"`
}

func tileWhere(t Tile) string { return fmt.Sprintf("z=%d AND x=%d AND y=%d", t.Z, t.X, t.Y) }
func failureDB(path string) (*DB, error) {
	d, e := openDB(path, true)
	if e != nil {
		return nil, e
	}
	if e = d.exec("PRAGMA trusted_schema=OFF; PRAGMA query_only=ON"); e != nil {
		d.close()
		return nil, e
	}
	return d, nil
}
func readFailures(path string, offset int) (FailurePage, error) {
	p := FailurePage{Rows: []FailureRow{}, Offset: offset}
	d, e := failureDB(path)
	if e != nil {
		return p, e
	}
	defer d.close()
	v, e := d.scalar("SELECT count(*) FROM xtak_fail")
	if e != nil {
		return p, e
	}
	p.Total, _ = strconv.ParseInt(v, 10, 64)
	has, e := d.scalar("SELECT 1 FROM sqlite_master WHERE type='table' AND name='xtak_fail_history'")
	if e != nil {
		return p, e
	}
	sql := "SELECT z,x,y,kind,reason,0,'' FROM xtak_fail ORDER BY z,y,x"
	if has == "1" {
		sql = "SELECT f.z,f.x,f.y,f.kind,f.reason,coalesce(h.attempts,0),coalesce(h.last_failure,'') FROM xtak_fail f LEFT JOIN xtak_fail_history h ON f.z=h.z AND f.x=h.x AND f.y=h.y ORDER BY f.z,f.y,f.x"
	}
	rows, e := d.query(sql + fmt.Sprintf(" LIMIT %d OFFSET %d", failurePageSize, offset))
	if e != nil {
		return p, e
	}
	for _, r := range rows {
		z, _ := strconv.Atoi(r[0])
		x, _ := strconv.ParseInt(r[1], 10, 64)
		y, _ := strconv.ParseInt(r[2], 10, 64)
		n, _ := strconv.ParseInt(r[5], 10, 64)
		p.Rows = append(p.Rows, FailureRow{Tile: Tile{z, x, y}, Kind: r[3], Reason: r[4], Attempts: n, Last: r[6]})
	}
	return p, nil
}
func validateSelection(path string, tiles []Tile) error {
	if len(tiles) < 1 || len(tiles) > failurePageSize {
		return fmt.Errorf("select 1–100 unresolved tiles")
	}
	d, e := failureDB(path)
	if e != nil {
		return e
	}
	defer d.close()
	if get(d, "scanned") != "yes" {
		return fmt.Errorf("initial coverage scan is not finished")
	}
	seen := map[Tile]bool{}
	for _, t := range tiles {
		if t.Z < 0 || t.Z > 44 || t.X < 0 || t.Y < 0 || t.X >= int64(1)<<t.Z || t.Y >= int64(1)<<t.Z || seen[t] {
			return fmt.Errorf("invalid or duplicate tile")
		}
		seen[t] = true
		v, e := d.scalar("SELECT 1 FROM xtak_fail WHERE " + tileWhere(t))
		if e != nil {
			return e
		}
		if v != "1" {
			return fmt.Errorf("selected tile is no longer unresolved")
		}
	}
	return nil
}
