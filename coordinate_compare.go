package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
)

// Preview is a coordinate-coverage observation, never a content or integrity attestation.
// Require a covering coordinate index before attempting a fast comparison. Old
// unindexed files keep the full r8 staging path.
func coordinateIndex(d *DB, schema string) (bool, error) {
	rows, e := d.query("PRAGMA " + schema + ".index_list('tiles')")
	if e != nil {
		return false, e
	}
	for _, r := range rows {
		if len(r) < 5 || r[4] != "0" {
			continue
		}
		cols, e := d.query("PRAGMA " + schema + ".index_info(" + q(r[1]) + ")")
		if e != nil {
			return false, e
		}
		if len(cols) < 3 {
			continue
		}
		wanted := map[string]bool{"zoom_level": true, "tile_column": true, "tile_row": true}
		for _, c := range cols[:3] {
			if len(c) > 2 {
				delete(wanted, c[2])
			}
		}
		if len(wanted) == 0 {
			return true, nil
		}
	}
	return false, nil
}
func stableFile(path string, before os.FileInfo) bool {
	after, e := os.Stat(path)
	return e == nil && os.SameFile(before, after) && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime()) && noSidecars(path) == nil
}
func compareCoordinates(ctx context.Context, existing, incoming, to, from string, total int64) (missing, payload int64, compared bool, err error) {
	if e := ctx.Err(); e != nil {
		return 0, 0, false, e
	}
	release, e := guardRead(existing)
	if e != nil {
		return 0, 0, false, e
	}
	defer release()
	second, e := guardRead(incoming)
	if e != nil {
		return 0, 0, false, e
	}
	defer second()
	a, e := os.Stat(existing)
	if e != nil {
		return 0, 0, false, e
	}
	b, e := os.Stat(incoming)
	if e != nil {
		return 0, 0, false, e
	}
	if e = noSidecars(existing); e != nil {
		return 0, 0, false, e
	}
	if e = noSidecars(incoming); e != nil {
		return 0, 0, false, e
	}
	d, e := openDB(existing, true)
	if e != nil {
		return 0, 0, false, e
	}
	defer d.close()
	if e = d.exec("PRAGMA trusted_schema=OFF; ATTACH DATABASE " + q(readonlyURI(incoming)) + " AS incoming; PRAGMA query_only=ON; BEGIN"); e != nil {
		return 0, 0, false, e
	}
	defer d.exec("ROLLBACK")
	for _, schema := range []string{"main", "incoming"} {
		ok, e := coordinateIndex(d, schema)
		if e != nil || !ok {
			return 0, 0, false, e
		}
	}
	row := "i.tile_row"
	if from != to {
		row = "((1 << i.zoom_level)-1-i.tile_row)"
	}
	// Batch by lexicographic coordinates (covering indexes in normal MBTiles).
	// Count payload bytes only for missing coordinates, not duplicate BLOBs.
	key := "(i.zoom_level,i.tile_column,i.tile_row)"
	last := "(-1,-1,-1)"
	var processed int64
	for {
		if e = ctx.Err(); e != nil {
			return 0, 0, false, e
		}
		rows, e := d.query("SELECT i.zoom_level,i.tile_column,i.tile_row FROM incoming.tiles i WHERE " + key + ">" + last + " ORDER BY i.zoom_level,i.tile_column,i.tile_row LIMIT 8192")
		if e != nil {
			return 0, 0, false, e
		}
		if len(rows) == 0 {
			break
		}
		r := rows[len(rows)-1]
		end := "(" + r[0] + "," + r[1] + "," + r[2] + ")"
		pred := key + ">" + last + " AND " + key + "<=" + end + " AND NOT EXISTS(SELECT 1 FROM main.tiles t WHERE t.zoom_level=i.zoom_level AND t.tile_column=i.tile_column AND t.tile_row=" + row + ")"
		// Separate coordinate count from payload query so all-duplicate batches stay index-only.
		n, e := countSQL(d, "SELECT count(*) FROM incoming.tiles i WHERE "+pred)
		if e != nil {
			return 0, 0, false, e
		}
		if n > 0 {
			v, e := d.scalar("SELECT coalesce(sum(length(i.tile_data)),0) FROM incoming.tiles i WHERE " + pred)
			if e != nil {
				return 0, 0, false, e
			}
			size, e := strconv.ParseInt(v, 10, 64)
			if e != nil {
				return 0, 0, false, e
			}
			payload += size
		}
		missing += n
		processed += int64(len(rows))
		last = end
	}
	if processed != total || !stableFile(existing, a) || !stableFile(incoming, b) {
		return 0, 0, false, fmt.Errorf("map changed during coordinate comparison; inspect again")
	}
	return missing, payload, true, ctx.Err()
}
