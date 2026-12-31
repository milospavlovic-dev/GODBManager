//go:build integration

package mssql

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

func TestEditRows(t *testing.T) {
	srv := openServer(t, "GODBM_TEST_DSN").(*server)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	const db = "godbm_edit_test"
	drop := `IF DB_ID(N'` + db + `') IS NOT NULL BEGIN ALTER DATABASE [` + db + `] SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE [` + db + `]; END`
	if _, err := srv.meta.ExecContext(ctx, drop+`; CREATE DATABASE [`+db+`]`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.meta.ExecContext(context.Background(), drop) })
	ses, err := srv.dbSession(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer ses.Close()
	exec := func(q string) {
		t.Helper()
		if _, err := ses.conn.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	one := func(q string) string {
		t.Helper()
		var s string
		if err := ses.conn.QueryRowContext(ctx, q).Scan(&s); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return s
	}
	id := func(name string) int64 {
		var n int64
		ses.conn.QueryRowContext(ctx, `SELECT OBJECT_ID(@p1)`, name).Scan(&n)
		return n
	}
	// Every type that can be edited, with values that lose precision easily.
	exec(`CREATE TYPE dbo.Phone FROM varchar(20)`)
	exec(`CREATE TABLE dbo.AllTypes (id int IDENTITY PRIMARY KEY, bi bigint, bt bit, de decimal(38,10), mo money, sm smallmoney, fl float, re real,
 d date, t time(7), dt datetime, sd smalldatetime, d2 datetime2(7), dof datetimeoffset(3), g uniqueidentifier, b binary(4), vb varbinary(max),
 c char(5), vc varchar(50) COLLATE Serbian_Latin_100_CI_AS, nv nvarchar(max), tx text, nt ntext, x xml, ph dbo.Phone, h hierarchyid, geo geography,
 sv sql_variant, calc AS (bi / 2))`)
	exec(`INSERT INTO dbo.AllTypes (bi,bt,de,mo,sm,fl,re,d,t,dt,sd,d2,dof,g,b,vb,c,vc,nv,tx,nt,x,ph,h,geo,sv) VALUES
 (9223372036854775807,1,1234567890123456789012345678.0123456789,-922337203685477.5808,1.0001,0.1E0,1.1,'0001-01-01','23:59:59.9999999',
 '20261225 10:20:30.997','20261225 10:21','9999-12-31 23:59:59.9999999','2026-12-25 10:20:30.123 +05:30',NEWID(),0x01020304,0xFF,'ab',N'Žika''s',
 N'line1' + CHAR(13) + CHAR(10) + N'C:\' + CHAR(13) + CHAR(10) + N'😀','old text',N'ntext ш',N'<a b="1">x</a>','061-1',hierarchyid::Parse('/1/'),geography::Point(44,20,4326),N'v'), (NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL)`)
	tid := id("dbo.AllTypes")
	load := func(id int64) engine.TableData {
		t.Helper()
		d, err := srv.EditRows(ctx, engine.NodeRef{DB: db, ID: id})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	// A long value under an alias type is cut on the server too.
	exec(`CREATE TYPE dbo.Notes FROM varchar(max)`)
	exec(`CREATE TABLE dbo.Alias (id int PRIMARY KEY, n dbo.Notes); INSERT dbo.Alias VALUES (1, REPLICATE(CAST('x' AS varchar(max)), 1000000))`)
	if d := load(id("dbo.Alias")); len(*d.Rows[0][1]) != editMaxChars+1 || len(d.Long) != 1 {
		t.Errorf("alias of varchar(max): %d characters, long %v", len(*d.Rows[0][1]), d.Long)
	}
	save := func(id int64, ch ...engine.DataChange) error {
		s, err := srv.ChangeScript(ctx, db, id, ch)
		if err != nil {
			return err
		}
		return srv.ApplyChanges(ctx, db, id, ch, s)
	}
	d := load(tid)
	if !d.Keyed || len(d.Rows) != 2 || d.NoPermission {
		t.Fatalf("data %+v", d)
	}
	// Writing back exactly what was read must match the row and change
	// nothing; the binary checksum proves it.
	sum := `SELECT CONVERT(varchar(100), HASHBYTES('SHA2_256', (SELECT bi,bt,de,mo,sm,fl,re,d,t,dt,sd,d2,dof,g,b,vb,c,vc,nv,CAST(tx AS varchar(max)) tx,CAST(nt AS nvarchar(max)) nt,x,ph FROM dbo.AllTypes ORDER BY id FOR XML RAW, BINARY BASE64)), 2)`
	before := one(sum)
	for r, row := range d.Rows {
		all := map[string]*string{}
		for i, c := range d.Columns {
			if c.ReadOnly == "" {
				all[c.Name] = row[i]
			}
		}
		if len(all) != 23 {
			t.Fatalf("%d editable columns", len(all))
		}
		if err := save(tid, engine.DataChange{Kind: "update", Old: row, Set: all}); err != nil {
			s, _ := srv.ChangeScript(ctx, db, tid, []engine.DataChange{{Kind: "update", Old: row, Set: all}})
			t.Fatalf("row %d: %v\n%s", r, err, s)
		}
	}
	if after := one(sum); after != before {
		t.Fatal("writing the same values back changed the data")
	}

	// Someone else changes only the letter case of the edited column.
	exec(`UPDATE dbo.AllTypes SET vc = UPPER(vc) WHERE id = 1`)
	err = save(tid, engine.DataChange{Kind: "update", Old: d.Rows[1], Set: map[string]*string{"bi": p("5")}},
		engine.DataChange{Kind: "update", Old: d.Rows[0], Set: map[string]*string{"vc": p("mine")}})
	var ce *engine.ChangeError
	if !errors.As(err, &ce) || ce.Index != 1 || !strings.Contains(ce.Msg, "(id = 1) was changed") {
		t.Fatalf("conflict: %v", err)
	}
	if one(`SELECT COUNT(*) FROM dbo.AllTypes WHERE bi = 5`) != "0" {
		t.Fatal("the other change of a refused script was saved")
	}
	// ... and any other column, for a delete.
	d = load(tid)
	exec(`UPDATE dbo.AllTypes SET bt = 0 WHERE id = 1`)
	if err := save(tid, engine.DataChange{Kind: "delete", Old: d.Rows[0]}); !errors.As(err, &ce) || ce.Index != 0 {
		t.Fatalf("delete of a changed row: %v", err)
	}

	// Constraint, trigger, unique swap and rowversion.
	exec(`CREATE TABLE dbo.P (code varchar(10) NOT NULL CONSTRAINT UQ_P UNIQUE, qty int NOT NULL CONSTRAINT CK_P CHECK (qty > 0), note nvarchar(10) NULL CONSTRAINT DF_P DEFAULT N'def', rv rowversion)`)
	exec(`CREATE TABLE dbo.PLog (code varchar(10))`)
	exec(`CREATE TRIGGER dbo.trP ON dbo.P AFTER INSERT, UPDATE, DELETE AS INSERT INTO dbo.PLog SELECT code FROM inserted UNION ALL SELECT code FROM deleted UNION ALL SELECT 'x' UNION ALL SELECT 'y'`)
	pid := id("dbo.P")
	ins := func(code, qty string) engine.DataChange {
		return engine.DataChange{Kind: "insert", Set: map[string]*string{"code": p(code), "qty": p(qty)}}
	}
	if err := save(pid, ins("a", "1"), ins("b", "2")); err != nil {
		t.Fatal(err)
	}
	d = load(pid)
	if !d.Keyed || len(d.Rows) != 2 || *d.Rows[0][2] != "def" || !d.Columns[0].Key {
		t.Fatalf("after insert %+v", d)
	}
	if err := save(pid, ins("c", "3"), ins("d", "0")); !errors.As(err, &ce) || ce.Index != 1 || !strings.Contains(ce.Msg, "CK_P") {
		t.Fatalf("check constraint: %v", err)
	}
	if one(`SELECT COUNT(*) FROM dbo.P`) != "2" {
		t.Fatal("part of a refused script was saved")
	}
	// A trigger writing several rows must not look like a changed row, and a
	// new row can take the key of a deleted one.
	if err := save(pid, ins("a", "9"), engine.DataChange{Kind: "delete", Old: d.Rows[0]},
		engine.DataChange{Kind: "update", Old: d.Rows[1], Set: map[string]*string{"note": nil}}); err != nil {
		t.Fatalf("with trigger: %v", err)
	}
	if got := one(`SELECT STRING_AGG(CONCAT(code, qty, ISNULL(note, '-')), ',') WITHIN GROUP (ORDER BY code) FROM dbo.P`); got != "a9def,b2-" {
		t.Fatalf("rows %s", got)
	}
	if err := save(pid, engine.DataChange{Kind: "delete", Old: d.Rows[1]}); !errors.As(err, &ce) {
		t.Fatalf("old rowversion: %v", err)
	}

	// The approved script must be the one that runs.
	d = load(pid)
	ch := []engine.DataChange{{Kind: "delete", Old: d.Rows[0]}}
	if err := srv.ApplyChanges(ctx, db, pid, ch, "USE [x]"); err == nil {
		t.Fatal("ran a script that was not approved")
	}

	// No key: rows are shown only, but new ones can be added. Long values are marked.
	exec(`CREATE TABLE dbo.Heap (a int, long nvarchar(max), bin varbinary(max))`)
	exec(`INSERT INTO dbo.Heap VALUES (1, REPLICATE(CAST(N'x' AS nvarchar(max)), 70000), CAST(REPLICATE(CAST('y' AS varchar(max)), 9000) AS varbinary(max)))`)
	d = load(id("dbo.Heap"))
	if d.Keyed || len(d.Long) != 2 {
		t.Fatalf("heap: keyed %v long %v", d.Keyed, d.Long)
	}
	if err := save(id("dbo.Heap"), engine.DataChange{Kind: "delete", Old: d.Rows[0], Long: []int{1, 2}}); err == nil {
		t.Fatal("changed a row without a key")
	}
	if err := save(id("dbo.Heap"), engine.DataChange{Kind: "insert", Set: map[string]*string{"a": p("2")}}); err != nil {
		t.Fatal(err)
	}
}

// Read only: for every table of the sample databases, the WHERE written for
// a row must find exactly that row.
func TestEditWhereFindsTheRow(t *testing.T) {
	srv := openServer(t, "GODBM_TEST_DSN").(*server)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	var keyed, checked atomic.Int32
	for _, db := range []string{"AdventureWorks2022", "WideWorldImporters"} {
		rows, err := srv.query(ctx, db, `SELECT object_id FROM {db}.sys.tables`)
		if err != nil {
			t.Fatal(err)
		}
		var ids []int64
		for rows.Next() {
			var id int64
			rows.Scan(&id)
			ids = append(ids, id)
		}
		rows.Close()
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for _, id := range ids {
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer func() { <-sem; wg.Done() }()
				d, err := srv.EditRows(ctx, engine.NodeRef{DB: db, ID: id})
				if err != nil {
					t.Errorf("%s.%s.%s: %v", db, d.Schema, d.Name, err)
					return
				}
				if !d.Keyed || len(d.Rows) == 0 {
					return
				}
				keyed.Add(1)
				tb, err := srv.editTable(ctx, db, id)
				if err != nil {
					t.Error(err)
					return
				}
				ses, err := srv.dbSession(ctx, db)
				if err != nil {
					t.Error(err)
					return
				}
				defer ses.Close()
				for _, r := range []int{0, len(d.Rows) / 2, len(d.Rows) - 1} {
					ch := engine.DataChange{Old: d.Rows[r]}
					for _, l := range d.Long {
						if l[0] == r {
							ch.Long = append(ch.Long, l[1])
						}
					}
					w, _, err := tb.where(ch, map[int]*string{})
					if err != nil {
						t.Errorf("%s: %v", tb.target(), err)
						continue
					}
					var n int
					if err := ses.conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+tb.target()+" WHERE "+w).Scan(&n); err != nil || n != 1 {
						t.Errorf("%s row %d: found %d, %v\nWHERE %.600s", tb.target(), r, n, err, w)
					}
					checked.Add(1)
				}
				if tb.memory { // run a real change, rolled back
					body, _, err := buildChanges(tb, []engine.DataChange{{Kind: "delete", Old: d.Rows[0]}})
					if err != nil {
						t.Error(err)
						return
					}
					body = strings.Replace(body, "COMMIT TRANSACTION;", "ROLLBACK TRANSACTION;", 1)
					if _, err := ses.conn.ExecContext(ctx, body); err != nil {
						t.Errorf("%s: %v", tb.target(), err)
					}
				}
			}()
		}
		wg.Wait()
	}
	t.Logf("%d tables, %d rows", keyed.Load(), checked.Load())
	if keyed.Load() < 80 {
		t.Errorf("only %d tables with a key", keyed.Load())
	}
	var id int64
	srv.meta.QueryRowContext(ctx, `SELECT OBJECT_ID(N'AdventureWorks2022.HumanResources.Shift')`).Scan(&id)
	if d, err := openServer(t, "GODBM_TEST_DSN_READER").(*server).EditRows(ctx, engine.NodeRef{DB: "AdventureWorks2022", ID: id}); err != nil || !d.NoPermission {
		t.Errorf("reader: NoPermission %v, %v", d.NoPermission, err)
	}
}
