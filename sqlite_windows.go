//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

var dll = syscall.NewLazyDLL(filepath.Join(os.Getenv("SystemRoot"), "System32", "winsqlite3.dll"))
var pOpen = dll.NewProc("sqlite3_open_v2")
var pClose = dll.NewProc("sqlite3_close")
var pErr = dll.NewProc("sqlite3_errmsg")
var pExec = dll.NewProc("sqlite3_exec")
var pPrepare = dll.NewProc("sqlite3_prepare_v2")
var pStep = dll.NewProc("sqlite3_step")
var pFinalize = dll.NewProc("sqlite3_finalize")
var pReset = dll.NewProc("sqlite3_reset")
var pBindInt = dll.NewProc("sqlite3_bind_int64")
var pBindBlob = dll.NewProc("sqlite3_bind_blob")
var pColCount = dll.NewProc("sqlite3_column_count")
var pColText = dll.NewProc("sqlite3_column_text")
var pBusy = dll.NewProc("sqlite3_busy_timeout")

type DB struct{ p, ins uintptr }

func cstr(p uintptr) string {
	if p == 0 {
		return ""
	}
	b := []byte{}
	for i := uintptr(0); i < 16*1024*1024; i++ {
		c := *(*byte)(unsafe.Pointer(p + i))
		if c == 0 {
			break
		}
		b = append(b, c)
	}
	return string(b)
}
func openDB(path string, ro bool) (*DB, error) {
	if e := dll.Load(); e != nil {
		return nil, fmt.Errorf("Windows SQLite unavailable: %w", e)
	}
	for _, p := range []*syscall.LazyProc{pOpen, pClose, pErr, pExec, pPrepare, pStep, pFinalize, pReset, pBindInt, pBindBlob, pColCount, pColText, pBusy} {
		if e := p.Find(); e != nil {
			return nil, fmt.Errorf("missing SQLite API: %w", e)
		}
	}
	s, e := syscall.BytePtrFromString(path)
	if e != nil {
		return nil, e
	}
	d := &DB{}
	flags := uintptr(1)
	if !ro {
		flags = 6
	}
	r, _, _ := pOpen.Call(uintptr(unsafe.Pointer(s)), uintptr(unsafe.Pointer(&d.p)), flags|0x40, 0)
	runtime.KeepAlive(s)
	if r != 0 {
		e := d.err(r)
		d.close()
		return nil, e
	}
	pBusy.Call(d.p, 5000)
	return d, nil
}
func (d *DB) err(r uintptr) error {
	if d.p == 0 {
		return sqlerr(int(r), "open failed")
	}
	p, _, _ := pErr.Call(d.p)
	return sqlerr(int(r), cstr(p))
}
func (d *DB) close() {
	if d.ins != 0 {
		pFinalize.Call(d.ins)
	}
	if d.p != 0 {
		pClose.Call(d.p)
	}
}
func (d *DB) exec(sql string) error {
	s, e := syscall.BytePtrFromString(sql)
	if e != nil {
		return e
	}
	r, _, _ := pExec.Call(d.p, uintptr(unsafe.Pointer(s)), 0, 0, 0)
	runtime.KeepAlive(s)
	if r != 0 {
		return d.err(r)
	}
	return nil
}
func (d *DB) prepare(sql string) (uintptr, error) {
	s, e := syscall.BytePtrFromString(sql)
	if e != nil {
		return 0, e
	}
	var p uintptr
	r, _, _ := pPrepare.Call(d.p, uintptr(unsafe.Pointer(s)), ^uintptr(0), uintptr(unsafe.Pointer(&p)), 0)
	runtime.KeepAlive(s)
	if r != 0 {
		return 0, d.err(r)
	}
	return p, nil
}
func (d *DB) query(sql string) ([][]string, error) {
	p, e := d.prepare(sql)
	if e != nil {
		return nil, e
	}
	defer pFinalize.Call(p)
	var rows [][]string
	for {
		r, _, _ := pStep.Call(p)
		if r == 101 {
			return rows, nil
		}
		if r != 100 {
			return nil, d.err(r)
		}
		n, _, _ := pColCount.Call(p)
		row := []string{}
		for i := uintptr(0); i < n; i++ {
			v, _, _ := pColText.Call(p, i)
			row = append(row, cstr(v))
		}
		rows = append(rows, row)
	}
}
func (d *DB) insertTile(z, x, y int64, b []byte) error {
	if d.ins == 0 {
		p, e := d.prepare("INSERT OR REPLACE INTO tiles(zoom_level,tile_column,tile_row,tile_data) VALUES(?,?,?,?)")
		if e != nil {
			return e
		}
		d.ins = p
	}
	p := d.ins
	defer pReset.Call(p)
	for i, v := range []int64{z, x, y} {
		r, _, _ := pBindInt.Call(p, uintptr(i+1), uintptr(v))
		if r != 0 {
			return d.err(r)
		}
	}
	r, _, _ := pBindBlob.Call(p, 4, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), ^uintptr(0))
	runtime.KeepAlive(b)
	if r != 0 {
		return d.err(r)
	}
	r, _, _ = pStep.Call(p)
	if r != 101 {
		return d.err(r)
	}
	return nil
}
