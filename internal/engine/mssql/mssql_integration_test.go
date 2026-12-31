//go:build integration

package mssql

import (
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

// collect is a ResultSink that records everything.
type collect struct {
	mu       sync.Mutex
	sets     [][]engine.Column
	rows     map[int][][]*string
	msgs     []engine.Message
	affected []int64
	plans    []string
	onRows   func()
}

func (c *collect) ResultSet(rs int, cols []engine.Column) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sets = append(c.sets, cols)
	return nil
}

func (c *collect) Rows(rs int, rows [][]*string) error {
	c.mu.Lock()
	if c.rows == nil {
		c.rows = map[int][][]*string{}
	}
	c.rows[rs] = append(c.rows[rs], rows...)
	f := c.onRows
	c.mu.Unlock()
	if f != nil {
		f()
	}
	return nil
}

func (c *collect) Message(m engine.Message) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.msgs = append(c.msgs, m)
	return nil
}

func (c *collect) RowsAffected(n int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.affected = append(c.affected, n)
	return nil
}

func (c *collect) Plan(plan string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.plans = append(c.plans, plan)
	return nil
}

func (c *collect) cell(t *testing.T, rs, row, col int) string {
	t.Helper()
	r := c.rows[rs]
	if row >= len(r) || col >= len(r[row]) {
		t.Fatalf("no cell rs=%d row=%d col=%d (rows=%v msgs=%+v)", rs, row, col, c.rows, c.msgs)
	}
	if r[row][col] == nil {
		return "NULL"
	}
	return *r[row][col]
}

func openSession(t *testing.T) (engine.Server, engine.Session) {
	t.Helper()
	dsn := os.Getenv("GODBM_TEST_DSN")
	if dsn == "" {
		t.Skip("GODBM_TEST_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	srv, err := New().Open(ctx, engine.Profile{Engine: "mssql", DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	s, err := srv.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return srv, s
}

func run(t *testing.T, s engine.Session, sql string) *collect {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	c := &collect{}
	if err := s.Execute(ctx, engine.Request{Text: sql}, c); err != nil {
		t.Fatalf("execute %q: %v", sql, err)
	}
	return c
}

// stateAfter checks that the tab still has its SPID, #temp table and open
// transaction. This is the whole point of "one connection per tab".
func stateAfter(t *testing.T, s engine.Session, spid string) {
	t.Helper()
	c := run(t, s, "SELECT @@SPID, @@TRANCOUNT, (SELECT COUNT(*) FROM #t)")
	if got := c.cell(t, 0, 0, 0); got != spid {
		t.Errorf("SPID after cancel = %s, want %s", got, spid)
	}
	if got := c.cell(t, 0, 0, 1); got != "1" {
		t.Errorf("@@TRANCOUNT after cancel = %s, want 1 (cancel must not roll back)", got)
	}
	if got := c.cell(t, 0, 0, 2); got != "1" {
		t.Errorf("#t rows after cancel = %s, want 1", got)
	}
}

func prepareState(t *testing.T, s engine.Session) string {
	t.Helper()
	c := run(t, s, "CREATE TABLE #t (i int); INSERT #t VALUES (1); BEGIN TRAN; SELECT @@SPID")
	spid := c.cell(t, 0, 0, 0)
	if spid != s.ID() {
		t.Fatalf("SELECT @@SPID = %s, session ID = %s", spid, s.ID())
	}
	return spid
}

func TestCancelWaitKeepsSession(t *testing.T) {
	_, s := openSession(t)
	spid := prepareState(t, s)

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(time.Second, cancel)
	start := time.Now()
	err := s.Execute(ctx, engine.Request{Text: "WAITFOR DELAY '00:00:30'"}, &collect{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Execute err = %v, want context.Canceled", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("cancel took %v", d)
	}
	stateAfter(t, s, spid)
}

func TestCancelWhileStreamingKeepsSession(t *testing.T) {
	_, s := openSession(t)
	spid := prepareState(t, s)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &collect{}
	var once sync.Once
	c.onRows = func() { once.Do(cancel) }
	err := s.Execute(ctx, engine.Request{Text: "SELECT a.object_id, b.name FROM sys.all_objects a CROSS JOIN sys.all_objects b"}, c)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Execute err = %v, want context.Canceled", err)
	}
	if len(c.rows[0]) == 0 {
		t.Fatal("no rows streamed before cancel")
	}
	stateAfter(t, s, spid)
}

func TestSessionDefaultsLikeSSMS(t *testing.T) {
	_, s := openSession(t)
	c := run(t, s, `SELECT arithabort, ansi_nulls, ansi_padding, ansi_warnings, concat_null_yields_null,
		quoted_identifier, ansi_null_dflt_on, transaction_isolation_level, lock_timeout, deadlock_priority, text_size
		FROM sys.dm_exec_sessions WHERE session_id = @@SPID`)
	want := []string{"1", "1", "1", "1", "1", "1", "1", "2", "-1", "0", "2147483647"}
	for i, w := range want {
		if got := c.cell(t, 0, 0, i); got != w {
			t.Errorf("column %d = %s, want %s", i, got, w)
		}
	}
}

func TestMessagesAndMultipleResultSets(t *testing.T) {
	_, s := openSession(t)
	c := run(t, s, "PRINT 'hello'; SELECT 1 AS a; SELECT 'x' AS b, NULL AS c; RAISERROR('warn', 10, 1);")
	if len(c.sets) != 2 {
		t.Fatalf("result sets = %d, want 2", len(c.sets))
	}
	if c.sets[1][0].Name != "b" || c.cell(t, 1, 0, 1) != "NULL" {
		t.Errorf("second result set wrong: %+v %v", c.sets[1], c.rows[1])
	}
	var texts []string
	for _, m := range c.msgs {
		texts = append(texts, m.Text)
	}
	if !strings.Contains(strings.Join(texts, "|"), "hello") || !strings.Contains(strings.Join(texts, "|"), "warn") {
		t.Errorf("messages = %q", texts)
	}
}

func TestErrorHasNumberAndLine(t *testing.T) {
	_, s := openSession(t)
	c := run(t, s, "SELECT 1;\nSELECT * FROM dbo.DoesNotExist;")
	var found bool
	for _, m := range c.msgs {
		if m.Error && m.Number == 208 && m.Line == 2 && m.Class == 16 {
			found = true
		}
	}
	if !found {
		t.Errorf("no error 208 on line 2: %+v", c.msgs)
	}
	// The session is still usable after an error.
	if got := run(t, s, "SELECT 42").cell(t, 0, 0, 0); got != "42" {
		t.Errorf("after error got %s", got)
	}
}

func TestParseRunsNothing(t *testing.T) {
	_, s := openSession(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	parse := func(sql string) *collect {
		c := &collect{}
		if err := s.Execute(ctx, engine.Request{Text: sql, Plan: engine.PlanParse}, c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	if c := parse("CREATE TABLE #parsed (a int); SELECT 1 AS a; SELECT * FROM dbo.no_such_table"); len(c.msgs) != 0 || len(c.sets) != 0 {
		t.Errorf("a good script gave %+v %+v", c.msgs, c.sets)
	}
	if c := parse("SELECT 1;\nSELEC 2 FROM"); len(c.msgs) == 0 || !c.msgs[0].Error || c.msgs[0].Line != 2 {
		t.Errorf("a bad script gave %+v", c.msgs)
	}
	// OFF would make the server run what follows.
	if c := parse("SELECT 1;\nSET PARSEONLY OFF;\nCREATE TABLE #parsed (a int); SELECT 1 AS a"); len(c.sets) != 0 || len(c.msgs) != 1 || !c.msgs[0].Error || c.msgs[0].Line != 2 {
		t.Errorf("SET PARSEONLY gave %+v %+v", c.msgs, c.sets)
	}
	// With every character that the server takes for a space.
	for _, r := range "\x00\x01\x0b\x1f\u0085\u00a0\u1680\u2000\u2003\u200b\u2028\u2029\u202f\u205f\u3000" {
		if c := parse("SET" + string(r) + "PARSEONLY OFF; SELECT 1 AS a"); len(c.sets) != 0 || len(c.msgs) != 1 {
			t.Errorf("SET %U PARSEONLY gave %+v %+v", r, c.msgs, c.sets)
		}
	}
	// The estimated plan has no such way out: its SET must be alone in a batch.
	for _, sql := range []string{"SET SHOWPLAN_XML OFF;\nCREATE TABLE #parsed (a int); SELECT 1 AS a", "SET SHOWPLAN_XML OFF", "CREATE TABLE #parsed (a int); SELECT 1 AS a"} {
		c := &collect{}
		if err := s.Execute(ctx, engine.Request{Text: sql, Plan: engine.PlanEstimated}, c); err != nil {
			t.Fatal(err)
		}
		if len(c.sets) != 0 {
			t.Errorf("the estimated plan ran %q: %+v", sql, c.sets)
		}
	}
	c := run(t, s, "SELECT OBJECT_ID('tempdb..#parsed')")
	if got := c.cell(t, 0, 0, 0); got != "NULL" {
		t.Errorf("Parse ran the script: object id %s", got)
	}
}

func TestColumnKinds(t *testing.T) {
	_, s := openSession(t)
	c := run(t, s, `SELECT CAST(1 AS tinyint) AS number, CAST(1 AS smallint) AS number, 1 AS number, CAST(1 AS bigint) AS number,
		CAST(0.5 AS decimal(9,2)) AS number, CAST(0.5 AS numeric(9,2)) AS number, CAST(-0.5 AS money) AS number, CAST(0.5 AS smallmoney) AS number,
		CAST(0.5 AS real) AS number, CAST(1e20 AS float) AS number, CAST(1 AS bit) AS bool,
		CAST('2026-12-25' AS date) AS date, CAST('10:11:12' AS time(0)) AS time, CAST('2026-12-25' AS smalldatetime) AS datetime,
		CAST('2026-12-25' AS datetime) AS datetime, CAST('2026-12-25' AS datetime2(3)) AS datetime, CAST('2026-12-25' AS datetimeoffset) AS datetimeoffset,
		N'x' AS [text], 0x01 AS [text], NEWID() AS [text], CAST(1 AS sql_variant) AS [text], CAST('<a/>' AS xml) AS [text]`)
	number := regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?(E[+-]?[0-9]+)?$`) // valid in JSON
	for i, col := range c.sets[0] {
		want := col.Name
		if want == "text" {
			want = ""
		}
		if col.Kind != want {
			t.Errorf("%s: kind %q, want %q", col.Type, col.Kind, want)
		}
		if v := c.cell(t, 0, 0, i); col.Kind == "number" && !number.MatchString(v) {
			t.Errorf("%s: %q is not a JSON number", col.Type, v)
		}
	}
}

func TestValueFormatting(t *testing.T) {
	_, s := openSession(t)
	c := run(t, s, `SELECT
		CAST(1 AS bit), CAST(12.50 AS decimal(10,2)), CAST(3.5 AS money),
		CAST('6F9619FF-8B86-D011-B42D-00C04FC964FF' AS uniqueidentifier),
		CAST(0x0A0B AS varbinary(10)),
		CAST('2026-12-24 10:11:12.1234567' AS datetime2(7)),
		CAST('2026-12-24 10:11:12.123' AS datetime),
		CAST('2026-12-24' AS date),
		CAST('2026-12-24 10:11:12.12 +01:00' AS datetimeoffset(2)),
		CAST(9223372036854775807 AS bigint),
		CAST(0.1 AS real), CAST(0.1 AS float), N'čćžšđ'`)
	want := []string{"1", "12.50", "3.5000", "6F9619FF-8B86-D011-B42D-00C04FC964FF", "0x0A0B",
		"2026-12-24 10:11:12.1234567", "2026-12-24 10:11:12.123", "2026-12-24",
		"2026-12-24 10:11:12.12 +01:00", "9223372036854775807", "0.1", "0.1", "čćžšđ"}
	for i, w := range want {
		if got := c.cell(t, 0, 0, i); got != w {
			t.Errorf("column %d (%s) = %q, want %q", i, c.sets[0][i].Type, got, w)
		}
	}
}
