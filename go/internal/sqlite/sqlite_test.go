//go:build cgo

package sqlite

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func open(t *testing.T) *DB {
	t.Helper()
	d, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func TestRoundTripAllTypes(t *testing.T) {
	d := open(t)
	if err := d.Exec("CREATE TABLE t(i INTEGER, f REAL, s TEXT, b BLOB, n TEXT)"); err != nil {
		t.Fatal(err)
	}
	blob := []byte{0, 1, 2, 0, 255}
	if err := d.Exec("INSERT INTO t VALUES(?,?,?,?,?)", int64(1)<<40, 2.5, "héllo 'quote' \"dq\" ;-- \x00after", blob, nil); err != nil {
		t.Fatal(err)
	}
	rows, err := d.Query("SELECT i,f,s,b,n FROM t")
	if err != nil || len(rows) != 1 {
		t.Fatal(err, rows)
	}
	r := rows[0]
	if r.Int(0) != 1<<40 || r.Float(1) != 2.5 || r.Str(2) != "héllo 'quote' \"dq\" ;-- \x00after" || r[4] != nil {
		t.Fatalf("bad row %#v", r)
	}
	if string(r[3].([]byte)) != string(blob) {
		t.Fatalf("blob %v", r[3])
	}
}

func TestInjectionIsHarmless(t *testing.T) {
	d := open(t)
	_ = d.Exec("CREATE TABLE t(s TEXT)")
	evil := "x'); DROP TABLE t;--"
	if err := d.Exec("INSERT INTO t VALUES(?)", evil); err != nil {
		t.Fatal(err)
	}
	rows, err := d.Query("SELECT s FROM t WHERE s=?", evil)
	if err != nil || len(rows) != 1 || rows[0].Str(0) != evil {
		t.Fatal(err, rows)
	}
}

func TestErrorsAreReported(t *testing.T) {
	d := open(t)
	if err := d.Exec("NOPE"); err == nil {
		t.Fatal("bad SQL accepted")
	}
	if _, err := d.Query("SELECT ?", 1, 2); err == nil || !strings.Contains(err.Error(), "placeholders") {
		t.Fatalf("argument count not checked: %v", err)
	}
	if err := d.Exec("SELECT ?", struct{}{}); err == nil {
		t.Fatal("unsupported type accepted")
	}
	_ = d.Exec("CREATE TABLE u(k INTEGER PRIMARY KEY)")
	_ = d.Exec("INSERT INTO u VALUES(?)", 1)
	if err := d.Exec("INSERT INTO u VALUES(?)", 1); err == nil {
		t.Fatal("duplicate key accepted")
	}
}

func TestTxCommitAndRollback(t *testing.T) {
	d := open(t)
	_ = d.Exec("CREATE TABLE t(k INTEGER)")
	if err := d.Tx(func(tx *Tx) error { return tx.Exec("INSERT INTO t VALUES(?)", 1) }); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	err := d.Tx(func(tx *Tx) error {
		_ = tx.Exec("INSERT INTO t VALUES(?)", 2)
		return boom
	})
	if err != boom {
		t.Fatal(err)
	}
	rows, _ := d.Query("SELECT COUNT(*) FROM t")
	if rows[0].Int(0) != 1 {
		t.Fatalf("rollback failed: %d rows", rows[0].Int(0))
	}
}

func TestPersistsAcrossReopenAndConcurrent(t *testing.T) {
	p := filepath.Join(t.TempDir(), "p.db")
	d, _ := Open(p)
	_ = d.Exec("CREATE TABLE t(k INTEGER)")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if err := d.Exec("INSERT INTO t VALUES(?)", i*100+j); err != nil {
					t.Error(err)
				}
			}
		}(i)
	}
	wg.Wait()
	d.Close()
	d2, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	rows, _ := d2.Query("SELECT COUNT(*) FROM t")
	if rows[0].Int(0) != 400 {
		t.Fatalf("got %d rows", rows[0].Int(0))
	}
	if err := d.Exec("SELECT 1"); err == nil {
		t.Fatal("closed DB still works")
	}
	if Version() == "" {
		t.Fatal("no version")
	}
}
