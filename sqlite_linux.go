//go:build linux && cgo

package main

/*
#cgo LDFLAGS: -lsqlite3
#include <sqlite3.h>
#include <stdlib.h>
static int bindblob(sqlite3_stmt *s, const void *p, int n){return sqlite3_bind_blob(s,4,p,n,SQLITE_TRANSIENT);}
*/
import "C"
import "unsafe"

type DB struct {
	p   *C.sqlite3
	ins *C.sqlite3_stmt
}

func openDB(path string, ro bool) (*DB, error) {
	s := C.CString(path)
	defer C.free(unsafe.Pointer(s))
	d := &DB{}
	flags := C.int(C.SQLITE_OPEN_READONLY)
	if !ro {
		flags = C.SQLITE_OPEN_READWRITE | C.SQLITE_OPEN_CREATE
	}
	r := C.sqlite3_open_v2(s, &d.p, flags|C.SQLITE_OPEN_URI, nil)
	if r != 0 {
		e := d.err(r)
		d.close()
		return nil, e
	}
	C.sqlite3_busy_timeout(d.p, 5000)
	return d, nil
}
func (d *DB) err(r C.int) error { return sqlerr(int(r), C.GoString(C.sqlite3_errmsg(d.p))) }
func (d *DB) close() {
	if d.ins != nil {
		C.sqlite3_finalize(d.ins)
	}
	if d.p != nil {
		C.sqlite3_close(d.p)
	}
}
func (d *DB) exec(sql string) error {
	s := C.CString(sql)
	defer C.free(unsafe.Pointer(s))
	r := C.sqlite3_exec(d.p, s, nil, nil, nil)
	if r != 0 {
		return d.err(r)
	}
	return nil
}
func (d *DB) prepare(sql string) (*C.sqlite3_stmt, error) {
	s := C.CString(sql)
	defer C.free(unsafe.Pointer(s))
	var p *C.sqlite3_stmt
	r := C.sqlite3_prepare_v2(d.p, s, -1, &p, nil)
	if r != 0 {
		return nil, d.err(r)
	}
	return p, nil
}
func (d *DB) query(sql string) ([][]string, error) {
	p, e := d.prepare(sql)
	if e != nil {
		return nil, e
	}
	defer C.sqlite3_finalize(p)
	var rows [][]string
	for {
		r := C.sqlite3_step(p)
		if r == C.SQLITE_DONE {
			return rows, nil
		}
		if r != C.SQLITE_ROW {
			return nil, d.err(r)
		}
		row := []string{}
		for i := C.int(0); i < C.sqlite3_column_count(p); i++ {
			row = append(row, C.GoString((*C.char)(unsafe.Pointer(C.sqlite3_column_text(p, i)))))
		}
		rows = append(rows, row)
	}
}
func (d *DB) insertTile(z, x, y int64, b []byte) error {
	if d.ins == nil {
		p, e := d.prepare("INSERT OR REPLACE INTO tiles(zoom_level,tile_column,tile_row,tile_data) VALUES(?,?,?,?)")
		if e != nil {
			return e
		}
		d.ins = p
	}
	p := d.ins
	defer C.sqlite3_reset(p)
	for i, v := range []int64{z, x, y} {
		if r := C.sqlite3_bind_int64(p, C.int(i+1), C.sqlite3_int64(v)); r != 0 {
			return d.err(r)
		}
	}
	if r := C.bindblob(p, unsafe.Pointer(&b[0]), C.int(len(b))); r != 0 {
		return d.err(r)
	}
	r := C.sqlite3_step(p)
	if r != C.SQLITE_DONE {
		return d.err(r)
	}
	return nil
}
