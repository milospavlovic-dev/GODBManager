package tsql

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// fillCatalog adds a table with columns that the server writes.
func fillCatalog() *Catalog {
	c := hintCatalog()
	c.SetColumns("AdventureWorks", 1, []ColumnInfo{
		{Name: "SalesOrderID", Detail: "PK, identity, int, not null", PK: true, Auto: "identity"},
		{Name: "CustomerID", Detail: "FK, int, not null"},
		{Name: "Total Due", Detail: "computed, money, null", Auto: "computed"},
		{Name: "OrderDate", Detail: "datetime2(7), null"},
		{Name: "Row", Detail: "timestamp, not null", Auto: "rowversion"},
		{Name: "ValidTo", Detail: "datetime2(7), not null", Auto: "period", Hidden: true},
	})
	return c
}

func TestStar(t *testing.T) {
	cat := fillCatalog()
	for _, tt := range []struct{ src, want string }{ // the whole script after it; empty: not offered
		{"SELECT *|\nFROM Sales.Customer", "SELECT CustomerID, PersonID\nFROM Sales.Customer"},
		{"SELECT *|FROM Sales.Customer c", "SELECT CustomerID, PersonIDFROM Sales.Customer c"},
		{"SELECT * |FROM Sales.Customer c", ""},
		{"SELECT c.*| FROM Sales.Customer c", "SELECT c.CustomerID, c.PersonID FROM Sales.Customer c"},
		{"SELECT [c].*|, 1 FROM Sales.Customer c", "SELECT [c].CustomerID, [c].PersonID, 1 FROM Sales.Customer c"},
		{"SELECT 1, *| FROM Sales.Customer c", "SELECT 1, CustomerID, PersonID FROM Sales.Customer c"},
		{"SELECT TOP (5) *| FROM Sales.Customer c", "SELECT TOP (5) CustomerID, PersonID FROM Sales.Customer c"},
		{"SELECT DISTINCT *| FROM Sales.Customer c", "SELECT DISTINCT CustomerID, PersonID FROM Sales.Customer c"},
		{"SELECT *| FROM Sales.Customer c JOIN dbo.vOrders ON 1 = 1", "SELECT c.CustomerID, c.PersonID, vOrders.SalesOrderID FROM Sales.Customer c JOIN dbo.vOrders ON 1 = 1"},
		{"SELECT *| FROM Sales.SalesOrderHeader", "SELECT SalesOrderID, CustomerID, [Total Due], OrderDate, Row FROM Sales.SalesOrderHeader"},
		{"WITH x AS (SELECT * FROM Sales.SalesOrderHeader) SELECT *| FROM x", "WITH x AS (SELECT * FROM Sales.SalesOrderHeader) SELECT SalesOrderID, CustomerID, [Total Due], OrderDate, Row FROM x"},
		{"SELECT * FROM (SELECT *| FROM Sales.Customer) d", "SELECT * FROM (SELECT CustomerID, PersonID FROM Sales.Customer) d"},
		{"CREATE TABLE #t (a int, b int)\nSELECT *| FROM #t", "CREATE TABLE #t (a int, b int)\nSELECT a, b FROM #t"},
		{"DELETE Sales.Customer OUTPUT deleted.*| WHERE 1 = 1", "DELETE Sales.Customer OUTPUT deleted.CustomerID, deleted.PersonID WHERE 1 = 1"},
		{"INSERT INTO Sales.Customer SELECT *| FROM Sales.Customer", "INSERT INTO Sales.Customer SELECT CustomerID, PersonID FROM Sales.Customer"},
		{"SELECT 'š', *| FROM Sales.Customer", "SELECT 'š', CustomerID, PersonID FROM Sales.Customer"},
		{"USE Shop\nSELECT *| FROM dbo.Lines", "USE Shop\nSELECT OrderID, [LineNo], Qty FROM dbo.Lines"},
		{"SELECT COUNT(*|) FROM Sales.Customer", ""},
		{"SELECT CustomerID *| FROM Sales.Customer", ""},
		{"SELECT (1) *| FROM Sales.Customer", ""},
		{"SELECT 2 *| FROM Sales.Customer", ""},
		{"SELECT CustomerID FROM Sales.Customer WHERE PersonID *|", ""},
		{"SELECT *| FROM Sales.Customer c JOIN dbo.nothing n ON 1 = 1", ""},
		{"SELECT *| FROM (SELECT 1 a, COUNT(*) FROM Sales.Customer) d", ""},
		{"SELECT *|", ""},
		{"-- SELECT *|", ""},
		{"/* SELECT *|", ""},
	} {
		if got := firstFill(tt.src, cat); got != tt.want {
			t.Errorf("%s\n got %s\nwant %s", tt.src, got, tt.want)
		}
	}
	// What is not known is asked for, and nothing is offered until then.
	empty := &Catalog{}
	empty.SetObjects("AdventureWorks", Objects{Schemas: []string{"Sales"}, Names: []string{"Customer"}, SchemaIx: []int{0}, Kinds: "T", IDs: []int64{2}})
	if r := Complete("SELECT * FROM Sales.Customer", 8, "AdventureWorks", empty); len(r.Items) != 0 || len(r.Need.Columns) != 1 {
		t.Errorf("%+v", r)
	}
	// A long list: a column to a line, under the first one.
	var cols []ColumnInfo
	for _, r := range "abcdefghijklmnopqrstuvwxyz" {
		cols = append(cols, ColumnInfo{Name: strings.Repeat(string(r), 6)})
	}
	cat.SetColumns("AdventureWorks", 2, cols)
	if got := firstFill("\tSELECT c.*| FROM Sales.Customer c", cat); !strings.HasPrefix(got, "\tSELECT c.aaaaaa,\n\t       c.bbbbbb,\n") || !strings.HasSuffix(got, "c.zzzzzz FROM Sales.Customer c") {
		t.Error(got)
	}
}

// firstFill returns the script after the first suggestion that writes a
// list, with | where the cursor goes when that is not the end of the list.
func firstFill(src string, cat *Catalog) string {
	pos := strings.Index(src, "|")
	src = src[:pos] + src[pos+1:]
	r := Complete(src, pos, "AdventureWorks", cat)
	if len(r.Items) == 0 || r.Items[0].Kind != SugFill {
		return ""
	}
	text := r.Items[0].Insert
	if b := r.Items[0].Back; b > 0 {
		text = text[:len(text)-b] + "|" + text[len(text)-b:]
	}
	return src[:r.From] + text + src[r.To:]
}

func TestInsertList(t *testing.T) {
	cat := fillCatalog()
	for _, tt := range []struct{ src, want string }{
		{"INSERT INTO Sales.SalesOrderHeader |", "INSERT INTO Sales.SalesOrderHeader (CustomerID, OrderDate)\nVALUES (|)"},
		{"INSERT Sales.SalesOrderHeader\n|", "INSERT Sales.SalesOrderHeader\n(CustomerID, OrderDate)\nVALUES (|)"},
		{"INSERT INTO Sales.SalesOrderHeader | VALUES (1)", "INSERT INTO Sales.SalesOrderHeader (CustomerID, OrderDate) VALUES (1)"},
		{"INSERT INTO Sales.SalesOrderHeader |\nSELECT 1", "INSERT INTO Sales.SalesOrderHeader (CustomerID, OrderDate)\nVALUES (|)\nSELECT 1"},
		{"INSERT INTO Sales.SalesOrderHeader (|", "INSERT INTO Sales.SalesOrderHeader (CustomerID, OrderDate)"},
		{"INSERT INTO Sales.SalesOrderHeader (|) VALUES (1)", "INSERT INTO Sales.SalesOrderHeader (CustomerID, OrderDate) VALUES (1)"},
		{"INSERT INTO Sales.SalesOrderHeader (|\nVALUES (1)", ""},
		{"INSERT INTO Sales.SalesOrderHeader (CustomerID, |", ""},
		{"INSERT INTO Sales.SalesOrderHeader (|, OrderDate)", ""},
		{"INSERT INTO Sales.SalesOrderHeader (CustomerID) |", ""},
		{"INSERT INTO Sales|", ""},
		{"INSERT INTO Sales.|", ""},
		{"CREATE TABLE #t (id int IDENTITY(1,1) PRIMARY KEY, a int, b AS a + 1, r rowversion, c int)\nINSERT INTO #t (|", "CREATE TABLE #t (id int IDENTITY(1,1) PRIMARY KEY, a int, b AS a + 1, r rowversion, c int)\nINSERT INTO #t (a, c)"},
		{"DECLARE @t TABLE (a int, c int)\nINSERT @t |", "DECLARE @t TABLE (a int, c int)\nINSERT @t (a, c)\nVALUES (|)"},
		{"MERGE Sales.Customer AS t USING dbo.vOrders AS s ON 1 = 1 WHEN NOT MATCHED THEN INSERT (|", "MERGE Sales.Customer AS t USING dbo.vOrders AS s ON 1 = 1 WHEN NOT MATCHED THEN INSERT (CustomerID, PersonID)"},
		{"CREATE INDEX i ON Sales.Customer (|", ""},
		{"CREATE TABLE x (a int REFERENCES Sales.Customer (|", ""},
	} {
		if got := firstFill(tt.src, cat); got != tt.want {
			t.Errorf("%s\n got %s\nwant %s", tt.src, got, tt.want)
		}
	}
}

func TestValuesHint(t *testing.T) {
	cat := fillCatalog()
	for _, tt := range []struct{ src, want string }{
		{"INSERT INTO Sales.SalesOrderHeader (OrderDate, CustomerID) VALUES (|", "OrderDate datetime2(7) NULL"},
		{"INSERT INTO Sales.SalesOrderHeader (OrderDate, CustomerID) VALUES (1, |)", "CustomerID int NOT NULL"},
		{"INSERT INTO Sales.SalesOrderHeader (OrderDate, CustomerID) VALUES (1, 2), (f(1, 2), |", "CustomerID int NOT NULL"},
		{"INSERT INTO Sales.SalesOrderHeader (OrderDate, CustomerID) OUTPUT inserted.SalesOrderID VALUES (1, |", "CustomerID int NOT NULL"},
		{"INSERT INTO Sales.SalesOrderHeader (OrderDate) VALUES (1, |", "-"},
		{"INSERT INTO Sales.SalesOrderHeader (what) VALUES (|", "what"},
		{"INSERT Sales.SalesOrderHeader VALUES (1, 2, |", "Row timestamp NOT NULL"},
		{"INSERT INTO Sales.SalesOrderHeader (OrderDate) VALUES (DATEADD(|", "datepart"},
		{"INSERT INTO Sales.SalesOrderHeader (OrderDate) VALUES ((SELECT |", ""},
		{"MERGE Sales.Customer AS t USING (VALUES (1)) AS s (a) ON 1 = 1 WHEN NOT MATCHED THEN INSERT (PersonID, CustomerID) VALUES (s.a, |", "CustomerID int"},
		{"MERGE Sales.Customer AS t USING (VALUES (|1)) AS s (a) ON 1 = 1", ""},
		{"SELECT * FROM (VALUES (|", ""},
		{"INSERT INTO Sales.SalesOrderHeader (OrderDate) VALUES (1) |", ""},
	} {
		pos := strings.Index(tt.src, "|")
		x := SignatureAt(tt.src[:pos]+tt.src[pos+1:], pos, "AdventureWorks", cat)
		got := ""
		if x.Name != "" {
			if got = "-"; x.Active >= 0 {
				got = x.Params[x.Active]
			}
		}
		if got != tt.want {
			t.Errorf("%s\n got %q\nwant %q", tt.src, got, tt.want)
		}
	}
	var cols []ColumnInfo
	var one []string
	for _, r := range "abcdefghijklmnopqrstuvwxyz" {
		cols = append(cols, ColumnInfo{Name: string(r) + "1"})
	}
	cat.SetColumns("AdventureWorks", 2, cols)
	for i := range cols {
		src := "INSERT Sales.Customer VALUES (" + strings.Join(one, ", ")
		if i > 0 {
			src += ", "
		}
		x := SignatureAt(src, len(src), "AdventureWorks", cat)
		if len(x.Params) > maxValues+2 || x.Active < 0 || x.Params[x.Active] != cols[i].Name {
			t.Fatalf("%d: %d of %v", i, x.Active, x.Params)
		}
		one = append(one, "1")
	}
}

func TestPair(t *testing.T) {
	for _, tt := range []struct{ src, want string }{ // the text at the cursor and the other one, with their offsets
		{"SELECT (a + (b))|", "15:) 7:("},
		{"SELECT (a + (b)|)", "14:) 12:("},
		{"SELECT |(a + (b))", "7:( 15:)"},
		{"SELECT '(' + (|1)", "13:( 15:)"},
		{"SELECT '(|' + (1)", ""},
		{"SELECT 1 -- (|\n)", ""},
		{"SELECT 1)|", "8:)"},
		{"SELECT (|1", ""},
		{"SELECT (1\nGO\nSELECT 2)|", "21:)"},
		{"BE|GIN SELECT CASE WHEN 1 = 1 THEN 2 END END", "0:BEGIN 40:END"},
		{"BEGIN SELECT CASE WHEN 1 = 1 THEN 2 END| END", "36:END 13:CASE"},
		{"BEGIN BEGIN TRAN; COMMIT END|", "25:END 0:BEGIN"},
		{"BEGIN TRY SELECT 1 END TRY BEGIN CATCH THROW END| CATCH", "45:END 27:BEGIN"},
		{"SELECT 1 END|", "9:END"},
		{"BEGIN| SELECT 1", ""},
		{"SELECT [CASE]| x", ""},
		{"SELECT š(1)|", "11:) 9:("},
		{"", ""},
		{"|", ""},
	} {
		pos := max(strings.Index(tt.src, "|"), 0)
		src := strings.Replace(tt.src, "|", "", 1)
		p, ok := PairAt(src, pos)
		got := ""
		show := func(r [2]int) string {
			return strconv.Itoa(r[0]) + ":" + src[r[0]:r[1]]
		}
		if ok {
			if got = show(p.At); !p.Alone {
				got += " " + show(p.Other)
			}
		}
		if got != tt.want {
			t.Errorf("%s\n got %q\nwant %q", tt.src, got, tt.want)
		}
	}
	src, _ := bigInput()
	src = "BEGIN\n" + src + "END"
	t0 := time.Now()
	if p, ok := PairAt(src, len(src)); !ok || p.Other[0] != 0 {
		t.Error(p, ok)
	}
	if d := time.Since(t0); d > 250*time.Millisecond {
		t.Errorf("too slow: %v", d)
	}
}

func FuzzFill(f *testing.F) {
	for _, s := range []string{"SELECT * FROM Sales.Customer", "INSERT INTO Sales.Customer (", "INSERT Sales.Customer VALUES (1), (", "INSERT", "MERGE Sales.Customer t USING x ON 1=1 WHEN NOT MATCHED THEN INSERT VALUES (", "SELECT .*", "BEGIN CASE ( END )", "OUTPUT *"} {
		f.Add(s, len(s))
	}
	cat := fillCatalog()
	f.Fuzz(func(t *testing.T, src string, pos int) {
		if r := Complete(src, pos, "AdventureWorks", cat); r.From > r.To || r.From < 0 || r.To > len(src) {
			t.Fatalf("bad range %d..%d of %d", r.From, r.To, len(src))
		}
		SignatureAt(src, pos, "AdventureWorks", cat)
		if p, ok := PairAt(src, pos); ok && (p.At[0] > p.At[1] || p.At[1] > len(src) || p.Other[1] > len(src)) {
			t.Fatal(p)
		}
	})
}
