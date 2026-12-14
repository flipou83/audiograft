//go:build cgo

// Package sqlite is a very small SQLite binding (about 200 lines) written directly on the C library, so that the
// program needs no third-party Go module. It needs cgo and libsqlite3 (Docker: libsqlite3-dev at build time,
// libsqlite3-0 at run time). One connection, one lock: simple and plenty for a single-user tool.
package sqlite

/*
#cgo LDFLAGS: -lsqlite3
#include <sqlite3.h>
#include <stdlib.h>

static int bind_text(sqlite3_stmt *s, int i, const char *v, int n) { return sqlite3_bind_text(s, i, v, n, SQLITE_TRANSIENT); }
static int bind_blob(sqlite3_stmt *s, int i, const void *v, int n) { return sqlite3_bind_blob(s, i, v, n, SQLITE_TRANSIENT); }
*/
import "C"

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"
)

// DB is one open database. Safe for concurrent use (calls are serialised).
type DB struct {
	mu sync.Mutex
	h  *C.sqlite3
}

// Open opens (or creates) the file. WAL mode, a busy timeout and foreign keys are set.
func Open(path string) (*DB, error) {
	cp := C.CString(path)
	defer C.free(unsafe.Pointer(cp))
	var h *C.sqlite3
	if rc := C.sqlite3_open_v2(cp, &h, C.SQLITE_OPEN_READWRITE|C.SQLITE_OPEN_CREATE|C.SQLITE_OPEN_FULLMUTEX, nil); rc != C.SQLITE_OK {
		msg := "cannot open"
		if h != nil {
			msg = C.GoString(C.sqlite3_errmsg(h))
			C.sqlite3_close(h)
		}
		return nil, fmt.Errorf("sqlite open %s: %s", path, msg)
	}
	d := &DB{h: h}
	C.sqlite3_busy_timeout(h, 5000)
	for _, p := range []string{"PRAGMA journal_mode=WAL", "PRAGMA synchronous=NORMAL", "PRAGMA foreign_keys=ON"} {
		if err := d.Exec(p); err != nil {
			d.Close()
			return nil, err
		}
	}
	return d, nil
}

// Close closes the database.
func (d *DB) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.h == nil {
		return nil
	}
	rc := C.sqlite3_close(d.h)
	d.h = nil
	if rc != C.SQLITE_OK {
		return errors.New("sqlite close failed")
	}
	return nil
}

func (d *DB) err(what string) error {
	return fmt.Errorf("sqlite %s: %s", what, C.GoString(C.sqlite3_errmsg(d.h)))
}

// prepare binds the arguments. Supported: nil, bool, int, int64, float64, string, []byte.
func (d *DB) prepare(q string, args []any) (*C.sqlite3_stmt, error) {
	cq := C.CString(q)
	defer C.free(unsafe.Pointer(cq))
	var st *C.sqlite3_stmt
	if rc := C.sqlite3_prepare_v2(d.h, cq, -1, &st, nil); rc != C.SQLITE_OK {
		return nil, d.err("prepare")
	}
	if n := int(C.sqlite3_bind_parameter_count(st)); n != len(args) {
		C.sqlite3_finalize(st)
		return nil, fmt.Errorf("sqlite: %d placeholders but %d arguments", n, len(args))
	}
	for i, a := range args {
		idx := C.int(i + 1)
		var rc C.int
		switch v := a.(type) {
		case nil:
			rc = C.sqlite3_bind_null(st, idx)
		case bool:
			n := 0
			if v {
				n = 1
			}
			rc = C.sqlite3_bind_int64(st, idx, C.sqlite3_int64(n))
		case int:
			rc = C.sqlite3_bind_int64(st, idx, C.sqlite3_int64(v))
		case int64:
			rc = C.sqlite3_bind_int64(st, idx, C.sqlite3_int64(v))
		case float64:
			rc = C.sqlite3_bind_double(st, idx, C.double(v))
		case string:
			cs := C.CString(v)
			rc = C.bind_text(st, idx, cs, C.int(len(v)))
			C.free(unsafe.Pointer(cs))
		case []byte:
			if len(v) == 0 {
				rc = C.sqlite3_bind_zeroblob(st, idx, 0)
			} else {
				rc = C.bind_blob(st, idx, unsafe.Pointer(&v[0]), C.int(len(v)))
			}
		default:
			C.sqlite3_finalize(st)
			return nil, fmt.Errorf("sqlite: unsupported argument type %T", a)
		}
		if rc != C.SQLITE_OK {
			e := d.err("bind")
			C.sqlite3_finalize(st)
			return nil, e
		}
	}
	return st, nil
}

// Exec runs statements that return nothing. Several statements separated by ';' are allowed only without arguments.
func (d *DB) Exec(q string, args ...any) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.h == nil {
		return errors.New("sqlite: closed")
	}
	if len(args) == 0 {
		cq := C.CString(q)
		defer C.free(unsafe.Pointer(cq))
		var msg *C.char
		if rc := C.sqlite3_exec(d.h, cq, nil, nil, &msg); rc != C.SQLITE_OK {
			e := fmt.Errorf("sqlite exec: %s", C.GoString(msg))
			C.sqlite3_free(unsafe.Pointer(msg))
			return e
		}
		return nil
	}
	st, err := d.prepare(q, args)
	if err != nil {
		return err
	}
	defer C.sqlite3_finalize(st)
	for {
		switch C.sqlite3_step(st) {
		case C.SQLITE_ROW:
			continue
		case C.SQLITE_DONE:
			return nil
		default:
			return d.err("step")
		}
	}
}

// Changes tells how many rows the last statement changed (call inside Tx or right after Exec if no one else writes).
func (d *DB) Changes() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return int(C.sqlite3_changes(d.h))
}

// Tx runs fn inside a transaction; it is rolled back when fn returns an error. Inside fn, use the *Tx, not the DB.
func (d *DB) Tx(fn func(t *Tx) error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.h == nil {
		return errors.New("sqlite: closed")
	}
	if e := d.execLocked("BEGIN IMMEDIATE"); e != nil {
		return e
	}
	t := &Tx{d: d}
	if err := fn(t); err != nil {
		_ = d.execLocked("ROLLBACK")
		return err
	}
	return d.execLocked("COMMIT")
}

func (d *DB) execLocked(q string) error {
	cq := C.CString(q)
	defer C.free(unsafe.Pointer(cq))
	var msg *C.char
	if rc := C.sqlite3_exec(d.h, cq, nil, nil, &msg); rc != C.SQLITE_OK {
		e := fmt.Errorf("sqlite %s: %s", q, C.GoString(msg))
		C.sqlite3_free(unsafe.Pointer(msg))
		return e
	}
	return nil
}

// Tx is a transaction in progress (the DB lock is held by Tx()).
type Tx struct{ d *DB }

// Exec runs one statement with arguments inside the transaction.
func (t *Tx) Exec(q string, args ...any) error {
	st, err := t.d.prepare(q, args)
	if err != nil {
		return err
	}
	defer C.sqlite3_finalize(st)
	for {
		switch C.sqlite3_step(st) {
		case C.SQLITE_ROW:
			continue
		case C.SQLITE_DONE:
			return nil
		default:
			return t.d.err("step")
		}
	}
}

// QueryLocked runs a SELECT inside Tx's function (the DB lock is already held by Tx, so Query would deadlock).
func (d *DB) QueryLocked(q string, args ...any) ([]Row, error) { return d.query(q, args) }

// Row is one result row: values are int64, float64, string, []byte or nil.
type Row []any

// Int, Float, Str read a column leniently (NULL gives the zero value).
func (r Row) Int(i int) int64 {
	switch v := r[i].(type) {
	case int64:
		return v
	case float64:
		return int64(v)
	}
	return 0
}
func (r Row) Float(i int) float64 {
	switch v := r[i].(type) {
	case int64:
		return float64(v)
	case float64:
		return v
	}
	return 0
}
func (r Row) Str(i int) string {
	switch v := r[i].(type) {
	case string:
		return v
	case []byte:
		return string(v)
	}
	return ""
}

// Query runs a SELECT and returns every row (use LIMIT: the rows are held in memory).
func (d *DB) Query(q string, args ...any) ([]Row, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.query(q, args)
}

func (d *DB) query(q string, args []any) ([]Row, error) {
	if d.h == nil {
		return nil, errors.New("sqlite: closed")
	}
	st, err := d.prepare(q, args)
	if err != nil {
		return nil, err
	}
	defer C.sqlite3_finalize(st)
	n := int(C.sqlite3_column_count(st))
	var out []Row
	for {
		switch C.sqlite3_step(st) {
		case C.SQLITE_ROW:
			row := make(Row, n)
			for i := 0; i < n; i++ {
				ci := C.int(i)
				switch C.sqlite3_column_type(st, ci) {
				case C.SQLITE_INTEGER:
					row[i] = int64(C.sqlite3_column_int64(st, ci))
				case C.SQLITE_FLOAT:
					row[i] = float64(C.sqlite3_column_double(st, ci))
				case C.SQLITE_TEXT:
					row[i] = C.GoStringN((*C.char)(unsafe.Pointer(C.sqlite3_column_text(st, ci))), C.sqlite3_column_bytes(st, ci))
				case C.SQLITE_BLOB:
					row[i] = C.GoBytes(C.sqlite3_column_blob(st, ci), C.sqlite3_column_bytes(st, ci))
				}
			}
			out = append(out, row)
		case C.SQLITE_DONE:
			return out, nil
		default:
			return nil, d.err("step")
		}
	}
}

// Version is the version of the C library in use.
func Version() string { return C.GoString(C.sqlite3_libversion()) }
