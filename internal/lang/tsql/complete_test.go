package tsql

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// testCatalog has the shape of AdventureWorks, small enough to read.
func testCatalog() *Catalog {
	c := &Catalog{Databases: []string{"AdventureWorks", "Other", "Shop"}}
	type ob struct {
		schema int
		name   string
		kind   ObjectKind
		cols   string
	}
	set := func(db string, schemas []string, base int64, list []ob, keys ...ForeignKey) {
		o := Objects{Schemas: schemas, Keys: keys}
		for i, x := range list {
			o.Names = append(o.Names, x.name)
			o.SchemaIx = append(o.SchemaIx, x.schema)
			o.Kinds += string(x.kind)
			o.IDs = append(o.IDs, base+int64(i))
		}
		c.SetObjects(db, o)
		for i, x := range list {
			var cols []ColumnInfo
			for _, n := range strings.Fields(x.cols) {
				cols = append(cols, ColumnInfo{Name: strings.TrimSuffix(strings.ReplaceAll(n, "~", " "), "*"), Detail: "int", PK: strings.HasSuffix(n, "*")})
			}
			c.SetColumns(db, base+int64(i), cols)
		}
	}
	set("AdventureWorks", []string{"dbo", "HumanResources", "Sales"}, 1, []ob{
		{2, "SalesOrderHeader", KindTable, "SalesOrderID CustomerID OrderDate"},
		{2, "Customer", KindTable, "CustomerID PersonID"},
		{1, "Employee", KindTable, "BusinessEntityID NationalIDNumber Group Job~Title"},
		{0, "vOrders", KindView, "SalesOrderID"},
		{0, "uspGetOrders", KindProc, ""},
		{0, "ufnTotal", KindScalar, ""},
		{0, "ufnLines", KindTableFunc, "LineNumber"},
		{0, "Clients", KindSynonym, "CustomerID PersonID"},
	})
	set("Other", []string{"dbo", "Sales"}, 1, []ob{{0, "Invoice", KindTable, "InvoiceID Total"}})
	key := func(name string, from, to int64, cols, refs string) ForeignKey {
		if name == "fk_log" { // a name with a space
			return ForeignKey{Name: name, From: from, To: to, Columns: []string{"Order No"}, RefColumns: []string{refs}}
		}
		return ForeignKey{Name: name, From: from, To: to, Columns: strings.Fields(cols), RefColumns: strings.Fields(refs)}
	}
	set("Shop", []string{"dbo"}, 1, []ob{
		{0, "Orders", KindTable, "OrderID* CustomerID BillTo ShipTo"},  // 1
		{0, "Customers", KindTable, "CustomerID* Name"},                // 2
		{0, "Addresses", KindTable, "AddressID* City"},                 // 3
		{0, "Lines", KindTable, "OrderID* LineNo* Qty"},                // 4
		{0, "Shipments", KindTable, "ShipmentID* OrderID LineNo Name"}, // 5
		{0, "Staff", KindTable, "StaffID* ManagerID"},                  // 6
		{0, "Notes", KindTable, "NoteID* CustomerID Name"},             // 7, no keys
		{0, "Country", KindTable, "Id* Name"},                          // 8, no keys
		{0, "City", KindTable, "Id* CountryId Name"},                   // 9, no keys
		{0, "Order Log", KindTable, "Order~No"},                        // 10
	},
		key("fk_cust", 1, 2, "CustomerID", "CustomerID"), key("fk_bill", 1, 3, "BillTo", "AddressID"), key("fk_ship", 1, 3, "ShipTo", "AddressID"),
		key("fk_line", 4, 1, "OrderID", "OrderID"), key("fk_shipment", 5, 4, "OrderID LineNo", "OrderID LineNo"),
		key("fk_mgr", 6, 6, "ManagerID", "StaffID"), key("fk_log", 10, 1, "Order~No", "OrderID"), key("fk_bad", 99, 1, "x", "y"))
	set("", []string{"sys", "INFORMATION_SCHEMA"}, -100, []ob{
		{0, "tables", KindView, "name object_id"}, {0, "sp_help", KindProc, ""}, {1, "TABLES", KindView, "TABLE_NAME"}})
	return c
}

type caseT struct {
	name, body string
	want       map[string][]string
}

func readCases(t *testing.T) []caseT {
	files, _ := filepath.Glob("testdata/intellisense/*.sql")
	if len(files) == 0 {
		t.Fatal("no cases")
	}
	var out []caseT
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, part := range strings.Split(string(b), "-- case: ")[1:] {
			name, rest, _ := strings.Cut(part, "\n")
			c := caseT{name: name, want: map[string][]string{}}
			for {
				line, tail, _ := strings.Cut(rest, "\n")
				key, val, ok := strings.Cut(strings.TrimPrefix(line, "-- "), ":")
				if !ok || !strings.HasPrefix(line, "-- ") {
					break
				}
				var list []string
				for _, v := range strings.Split(val, ",") {
					if v = strings.TrimSpace(v); v != "" {
						list = append(list, v)
					}
				}
				c.want[key], rest = list, tail
			}
			c.body = strings.TrimRight(rest, "\n")
			out = append(out, c)
		}
	}
	return out
}

func TestCompleteCorpus(t *testing.T) {
	cat := testCatalog()
	for _, c := range readCases(t) {
		t.Run(c.name, func(t *testing.T) {
			// A case may have several cursors; their lists are joined.
			src := strings.ReplaceAll(c.body, "|", "")
			var labels []string
			soft := true
			off := 0
			for i, part := range strings.Split(c.body, "|") {
				if i == strings.Count(c.body, "|") {
					break
				}
				off += len(part)
				r := Complete(src, off, "AdventureWorks", cat)
				soft = soft && r.Soft
				for _, x := range r.Items {
					labels = append(labels, x.Label)
				}
				if r.From > off || r.To < off || r.To > len(src) {
					t.Fatalf("replaces %d..%d, cursor %d", r.From, r.To, off)
				}
				if len(r.Need.Columns)+len(r.Need.Objects) > 0 {
					t.Fatalf("needs %+v", r.Need)
				}
			}
			has := map[string]bool{}
			for _, l := range labels {
				has[l] = true
			}
			show := labels[:min(len(labels), 25)]
			if len(c.want) == 0 {
				t.Fatal("the case expects nothing")
			}
			for key, list := range c.want {
				switch key {
				case "first":
					if len(labels) < len(list) || strings.Join(labels[:len(list)], ",") != strings.Join(list, ",") {
						t.Errorf("first %v, got %v", list, show)
					}
				case "expect":
					for _, w := range list {
						if !has[w] {
							t.Errorf("no %s in %v", w, show)
						}
					}
				case "not":
					for _, w := range list {
						if has[w] {
							t.Errorf("%s must not be in %v", w, show)
						}
					}
				case "none":
					if len(labels) > 0 {
						t.Errorf("not empty: %v", show)
					}
				case "soft":
					if !soft {
						t.Error("not soft")
					}
				default:
					t.Fatalf("unknown directive %q", key)
				}
			}
		})
	}
}

func TestCompleteInsert(t *testing.T) {
	cat := testCatalog()
	tests := []struct{ src, want string }{ // the script after the first suggestion
		{"USE Shop\nSELECT * FROM dbo.Orders o JOIN dbo.[Order Log] ON |", "USE Shop\nSELECT * FROM dbo.Orders o JOIN dbo.[Order Log] ON [Order Log].[Order No] = o.OrderID"},
		{"USE Shop\nSELECT * FROM dbo.Orders o JOIN dbo.Lines l ON l.|", "USE Shop\nSELECT * FROM dbo.Orders o JOIN dbo.Lines l ON l.OrderID = o.OrderID"},
		{"USE Shop\nSELECT * FROM dbo.Lines l JOIN dbo.Shipments s ON s.|", "USE Shop\nSELECT * FROM dbo.Lines l JOIN dbo.Shipments s ON s.OrderID = l.OrderID AND s.[LineNo] = l.[LineNo]"},
		{"SELECT e.gr| FROM HumanResources.Employee e", "SELECT e.[Group] FROM HumanResources.Employee e"},
		{"SELECT e.job| FROM HumanResources.Employee e", "SELECT e.[Job Title] FROM HumanResources.Employee e"},
		{"SELECT * FROM Sales.[Cu|\nWHERE [x] = 1", "SELECT * FROM Sales.[Customer]\nWHERE [x] = 1"},
		{"SELECT * FROM Sales.[Cu|] c", "SELECT * FROM Sales.[Customer] c"},
		{"SELECT * FROM Sales.Cus|tom", "SELECT * FROM Sales.Customer"},
		{"DECLARE @o TABLE (CustomerID int)\nSELECT cust| FROM @o JOIN Sales.Customer c ON 1 = 1", "DECLARE @o TABLE (CustomerID int)\nSELECT [@o].CustomerID FROM @o JOIN Sales.Customer c ON 1 = 1"},
		{"CREATE TABLE #Big (a int)\nSELECT * FROM bi|", "CREATE TABLE #Big (a int)\nSELECT * FROM #Big"},
		{"CREATE TABLE #Big (a int)\nSELECT * FROM [#b|", "CREATE TABLE #Big (a int)\nSELECT * FROM [#Big]"},
		{"DECLARE @Total int\nSELECT @t|", "DECLARE @Total int\nSELECT @Total"},
		{"SELECT 'š', c.per| FROM Sales.Customer c", "SELECT 'š', c.PersonID FROM Sales.Customer c"},
	}
	for _, tt := range tests {
		pos := strings.Index(tt.src, "|")
		src := tt.src[:pos] + tt.src[pos+1:]
		r := Complete(src, pos, "AdventureWorks", cat)
		if len(r.Items) == 0 {
			t.Errorf("%s: nothing", tt.src)
			continue
		}
		if got := src[:r.From] + r.Items[0].Insert + src[r.To:]; got != tt.want {
			t.Errorf("%s\n got %s\nwant %s", tt.src, got, tt.want)
		}
	}
}

// Complete asks for what it does not have, and only for that.
func TestCompleteNeed(t *testing.T) {
	c := &Catalog{}
	src := "SELECT o. FROM Sales.Orders o"
	r := Complete(src, 9, "X", c)
	if fmt.Sprint(r.Need.Objects) != "[X]" || len(r.Need.Columns) != 0 {
		t.Fatalf("empty catalog: %+v", r.Need)
	}
	c.SetObjects("X", Objects{Schemas: []string{"Sales"}, Names: []string{"Orders", "Other"}, SchemaIx: []int{0, 0}, Kinds: "TT", IDs: []int64{7, 8}})
	r = Complete(src, 9, "x", c)
	if len(r.Need.Objects) != 0 || fmt.Sprint(r.Need.Columns) != "[{x [7]}]" {
		t.Fatalf("with objects: %+v", r.Need)
	}
	c.SetColumns("X", 7, []ColumnInfo{{Name: "OrderID"}})
	r = Complete(src, 9, "X", c)
	if len(r.Need.Columns) != 0 || len(r.Items) != 1 {
		t.Fatalf("with columns: %+v", r)
	}
	// A list with bad lengths or indexes must not panic.
	c.SetObjects("X", Objects{Schemas: []string{"a"}, Names: []string{"b", "c"}, SchemaIx: []int{5, 0}, Kinds: "T", IDs: []int64{1, 2}})
}

func FuzzComplete(f *testing.F) {
	for _, s := range []string{"SELECT o. FROM Sales.Customer o", "WITH x AS (", "[", "((", "a.b.c.d.", "GO\nGO", "FROM (", ")(", "CREATE TABLE (", "INSERT INTO t (", "TOP (", "'", "MERGE t USING (", "DECLARE @a TABLE (", "WITH a AS (SELECT * FROM a) SELECT a. FROM a", "SELECT * INTO #t FROM #t", "CREATE PROC p (@a", "CREATE FUNCTION f() RETURNS @t"} {
		f.Add(s, len(s))
	}
	cat := testCatalog()
	f.Fuzz(func(t *testing.T, src string, pos int) {
		r := Complete(src, pos, "AdventureWorks", cat)
		if r.From > r.To || r.From < 0 || r.To > len(src) {
			t.Fatalf("bad range %d..%d of %d", r.From, r.To, len(src))
		}
	})
}

// Every prefix of real scripts, as when they are typed.
func TestCompleteWhileTyping(t *testing.T) {
	cat := testCatalog()
	for _, c := range readCases(t) {
		src := strings.ReplaceAll(c.body, "|", "")
		for i := 0; i <= len(src); i++ {
			if i < len(src) && !utf8.RuneStart(src[i]) {
				continue
			}
			Complete(src[:i], i, "AdventureWorks", cat)
			Complete(src, i, "AdventureWorks", cat)
		}
	}
}

// While a parenthesis is open everything after it is inside it.
func TestCompleteWithOpenParenthesis(t *testing.T) {
	cat := testCatalog()
	for _, c := range readCases(t) {
		src := strings.ReplaceAll(c.body, "|", "")
		for i := range len(src) {
			if src[i] == ')' {
				open := src[:i] + src[i+1:]
				Complete(open, i, "AdventureWorks", cat)
				Complete(open, len(open), "AdventureWorks", cat)
			}
		}
	}
	const src = "WITH c AS (SELECT 1 AS n, MAX(x FROM t JOIN c ON "
	Complete(src, len(src), "", &Catalog{})
}

// bigInput is the size that ADR-0008 asks for: 10k lines and 20k objects.
func bigInput() (string, *Catalog) {
	cat := testCatalog()
	o := Objects{Schemas: []string{"dbo", "Sales"}}
	for i := range 20000 {
		o.Names = append(o.Names, fmt.Sprintf("CustomerOrderDetail%d", i))
		o.SchemaIx = append(o.SchemaIx, i%2)
		o.IDs = append(o.IDs, int64(i+1))
	}
	o.Kinds = strings.Repeat("T", 20000)
	cat.SetObjects("Big", o)
	part := "SELECT o.SalesOrderID, COUNT(*) AS n\nFROM Sales.SalesOrderHeader AS o -- note\nJOIN Sales.Customer AS c ON c.CustomerID = o.CustomerID\nWHERE o.OrderDate > '2020-01-01' AND c.PersonID IN (1, 2, 3)\nGROUP BY o.SalesOrderID\n"
	return strings.Repeat(part, 2000), cat
}

func BenchmarkComplete(b *testing.B) {
	src, cat := bigInput()
	src += "SELECT * FROM cod"
	for b.Loop() {
		Complete(src, len(src), "Big", cat)
	}
}

// A long script that is full of its own names, in one batch and in many.
func TestScriptNamesAreFast(t *testing.T) {
	_, cat := bigInput()
	part := "DECLARE @v%d int = 1\nSELECT o.*, c.PersonID INTO #t%d FROM Sales.SalesOrderHeader o JOIN Sales.Customer c ON c.CustomerID = o.CustomerID\n;WITH x AS (SELECT * FROM #t%d) SELECT * FROM x\n"
	for _, sep := range []string{"", "GO\n"} {
		var b strings.Builder
		for i := range 3000 {
			fmt.Fprintf(&b, part+sep, i, i, i)
		}
		src := b.String() + ";WITH y AS (SELECT * FROM #t2999) SELECT y. FROM y"
		best := time.Hour
		for range 3 {
			t0 := time.Now()
			if r := Complete(src, len(src)-len(" FROM y"), "AdventureWorks", cat); len(r.Items) != 4 {
				t.Fatalf("%d items", len(r.Items))
			}
			best = min(best, time.Since(t0))
		}
		t.Logf("%d KB: %v", len(src)>>10, best)
		if best > 400*time.Millisecond {
			t.Fatalf("too slow: %v", best)
		}
	}
}

func TestCompleteIsFast(t *testing.T) {
	src, cat := bigInput()
	src += "SELECT * FROM cod"
	best := time.Hour
	for range 5 {
		t0 := time.Now()
		if r := Complete(src, len(src), "Big", cat); len(r.Items) != MaxItems || !r.More {
			t.Fatalf("%d items, more %v", len(r.Items), r.More)
		}
		best = min(best, time.Since(t0))
	}
	t.Logf("%d KB, 20k objects: %v", len(src)>>10, best)
	if best > 250*time.Millisecond { // generous, so a busy machine does not fail it
		t.Fatalf("too slow: %v", best)
	}
}
