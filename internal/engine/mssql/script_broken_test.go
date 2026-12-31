package mssql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"
)

var errBroken = errors.New("the connection broke")

// brokenDB answers each query, by a part of its text, with rows and then
// with an error or the end.
type brokenDB []struct {
	match string
	rows  [][]driver.Value
	err   error
}

func (b brokenDB) Connect(context.Context) (driver.Conn, error) { return brokenConn{b}, nil }
func (b brokenDB) Driver() driver.Driver                        { return nil }

type brokenConn struct{ db brokenDB }

func (brokenConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not here") }
func (brokenConn) Close() error                        { return nil }
func (brokenConn) Begin() (driver.Tx, error)           { return nil, errors.New("not here") }
func (c brokenConn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	for _, a := range c.db {
		if strings.Contains(q, a.match) {
			return &brokenRows{rows: a.rows, err: a.err}, nil
		}
	}
	return &brokenRows{err: io.EOF}, nil
}

type brokenRows struct {
	rows [][]driver.Value
	err  error
}

func (r *brokenRows) Columns() []string {
	if len(r.rows) == 0 {
		return []string{"x"}
	}
	return make([]string, len(r.rows[0]))
}
func (r *brokenRows) Close() error { return nil }
func (r *brokenRows) Next(dest []driver.Value) error {
	if len(r.rows) == 0 {
		return r.err
	}
	copy(dest, r.rows[0])
	if len(r.rows) == 1 {
		r.rows = [][]driver.Value{}
	} else {
		r.rows = r.rows[1:]
	}
	return nil
}

// A script must not come out shorter because the connection broke while the
// catalog was being read (ADR-0018).
func TestScriptStopsWhenReadingBreaks(t *testing.T) {
	ctx := context.Background()
	run := func(db brokenDB, f func(s *server, w *scriptWriter) error) error {
		c := sql.OpenDB(db)
		defer c.Close()
		return f(&server{meta: c}, &scriptWriter{db: "d"})
	}
	for name, err := range map[string]error{
		"index columns": run(brokenDB{{"ProductMajorVersion", [][]driver.Value{{int64(16)}}, io.EOF}, {"sys.index_columns", [][]driver.Value{{int64(1), "a", false, false, int64(1), int64(0), int64(1)}}, errBroken}},
			func(s *server, w *scriptWriter) error { _, err := s.tableIndexes(ctx, "d", 1); return err }),
		"foreign key columns": run(brokenDB{
			{"sys.foreign_key_columns", [][]driver.Value{{"a", "b"}}, errBroken},
			{"sys.foreign_keys", [][]driver.Value{{int64(5), "fk", "dbo", "t", false, false, false, "NO_ACTION", "NO_ACTION"}}, io.EOF}},
			func(s *server, w *scriptWriter) error { return s.scriptForeignKeys(ctx, w, "d", 1, "[t]") }),
		"triggers": run(brokenDB{{"tr.is_disabled", nil, errBroken}},
			func(s *server, w *scriptWriter) error { return s.scriptTriggers(ctx, w, "d", 1, "[t]", false) }),
		"module": run(brokenDB{{"sys.all_sql_modules", nil, errBroken}},
			func(s *server, w *scriptWriter) error { _, _, _, err := s.module(ctx, "d", 1); return err }),
		"statistics": run(brokenDB{{"sys.stats_columns", [][]driver.Value{{int64(2), "s", "", false, false, "a"}}, errBroken}},
			func(s *server, w *scriptWriter) error { return s.scriptStatistics(ctx, w, "d", 1, "[t]") }),
		"version": run(brokenDB{{"ProductMajorVersion", nil, errBroken}},
			func(s *server, w *scriptWriter) error { _, err := s.tableIndexes(ctx, "d", 1); return err }),
	} {
		if !errors.Is(err, errBroken) {
			t.Errorf("%s: the error is %v", name, err)
		}
	}
}

// A read of the version that failed must not be remembered: the scripts after
// it would leave out what newer versions have.
func TestMajorVersionIsAskedAgain(t *testing.T) {
	ctx := context.Background()
	bad, good := sql.OpenDB(brokenDB{{"ProductMajorVersion", nil, errBroken}}), sql.OpenDB(brokenDB{{"ProductMajorVersion", [][]driver.Value{{int64(16)}}, io.EOF}})
	defer bad.Close()
	defer good.Close()
	s := &server{meta: bad}
	if v, err := s.majorVersion(ctx); err == nil {
		t.Errorf("version %d without an answer", v)
	}
	s.meta = good
	if v, err := s.majorVersion(ctx); v != 16 || err != nil {
		t.Errorf("version %d %v", v, err)
	}
	s.meta = bad // kept now
	if v, err := s.majorVersion(ctx); v != 16 || err != nil {
		t.Errorf("version %d %v", v, err)
	}
}

// A login that is not told its own name can connect all the same.
func TestInfoWithoutLoginName(t *testing.T) {
	// Without the name of the server it is no answer: listeners go by it.
	x := sql.OpenDB(brokenDB{{"SUSER_SNAME", [][]driver.Value{{nil, "16.0", nil, "l"}}, io.EOF}})
	defer x.Close()
	if i, err := (&server{meta: x}).Info(context.Background()); err == nil {
		t.Errorf("no name, but %+v", i)
	}
	c := sql.OpenDB(brokenDB{{"SUSER_SNAME", [][]driver.Value{{"SQL01", "16.0", nil, nil}}, io.EOF}})
	defer c.Close()
	if i, err := (&server{meta: c}).Info(context.Background()); err != nil || i.ServerName != "SQL01" || i.Login != "" {
		t.Errorf("%+v %v", i, err)
	}
}
