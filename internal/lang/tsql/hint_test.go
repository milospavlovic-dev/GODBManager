package tsql

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// hintCatalog is testCatalog with details of a few objects.
func hintCatalog() *Catalog {
	c := testCatalog()
	null, one := "NULL", "1"
	rows := int64(31465)
	d := c.dbs["adventureworks"]
	for _, o := range d.Objects {
		o.detail = &ObjectDetail{}
	}
	d.byID[1].detail = &ObjectDetail{Rows: &rows, Note: "Orders."}
	d.byID[5].detail = &ObjectDetail{Params: []Param{{Name: "@CustomerID", Type: "int"}, {Name: "@From", Type: "date", Default: &null}, {Name: "@Count", Type: "int", Output: true, Default: &one}}}
	d.byID[6].detail = &ObjectDetail{Params: []Param{{Name: "@id", Type: "int"}}, Returns: "money"}
	d.byID[7].detail = &ObjectDetail{Params: []Param{{Name: "@id", Type: "int"}, {Name: "@n", Type: "int"}}}
	c.system.byID[-99].detail = &ObjectDetail{Params: []Param{{Name: "@objname", Type: "nvarchar(776)", Default: &null}}}
	return c
}

func TestSignature(t *testing.T) {
	cat := hintCatalog()
	tests := []struct{ src, want string }{ // name, the active parameter; empty: none
		{"SELECT DATEADD(|", "DATEADD datepart"},
		{"SELECT DATEADD(day, |", "DATEADD number"},
		{"SELECT DATEADD(day, 1, |) FROM x", "DATEADD date"},
		{"SELECT DATEADD(day, 1, x)|", ""},
		{"SELECT ISNULL(DATEADD(day, 1, x), |", "ISNULL replacement_value"},
		{"SELECT ISNULL((1 + |2), 1)", "ISNULL check_expression"},
		{"SELECT COALESCE(a, b, c|", "COALESCE expression"},
		{"SELECT CONCAT(a, b, c|", "CONCAT string_value_2"},
		{"SELECT GETDATE(|)", "GETDATE -"},
		{"SELECT CAST(x AS |", "CAST expression AS data_type"},
		{"SELECT CAST(x AS char(|", "CAST expression AS data_type"},
		{"DECLARE @a char(|", ""},
		{"SELECT CHAR(|", "CHAR integer_expression"},
		{"SELECT LEFT('a, b|', 2)", "LEFT character_expression"},
		{"SELECT 1 -- LEFT(|", ""},
		{"SELECT ISNULL((SELECT |", ""},
		{"INSERT INTO format (|", ""},
		{"SELECT dbo.ufnTotal(|", "dbo.ufnTotal @id int"},
		{"SELECT * FROM dbo.ufnLines(1, |", "dbo.ufnLines @n int"},
		{"INSERT INTO Sales.Customer (|", ""},
		{"ALTER FUNCTION dbo.ufnTotal (|", ""},
		{"EXEC dbo.uspGetOrders |", "dbo.uspGetOrders @CustomerID int"},
		{"EXEC uspGetOrders 1, |", "dbo.uspGetOrders @From date = NULL"},
		{"EXEC dbo.uspGetOrders 1, 'x', @c OUTPUT|", "dbo.uspGetOrders @Count int = 1 OUTPUT"},
		{"DECLARE @r int EXEC @r = dbo.uspGetOrders @From = |", "dbo.uspGetOrders @From date = NULL"},
		{"EXEC dbo.uspGetOrders @From = '2020', |", "dbo.uspGetOrders @CustomerID int"},
		{"EXEC dbo.uspGetOrders @From = 1, @CustomerID = 2, |", "dbo.uspGetOrders @Count int = 1 OUTPUT"},
		{"EXEC dbo.uspGetOrders\n  @CustomerID = 1,\n  @From = |", "dbo.uspGetOrders @From date = NULL"},
		{"EXEC dbo.uspGetOrders 1\n|", ""},
		{"EXEC dbo.uspGetOrders 1, 2, 3, |", "dbo.uspGetOrders -"},
		{"EXEC dbo.uspGet|", ""},
		{"EXEC dbo.uspGetOrders 1; SELECT |", ""},
		{"EXEC sp_help |", "sys.sp_help @objname nvarchar(776) = NULL"},
		{"EXEC @sql |", ""},
		{"EXEC ('x' + |", ""},
	}
	for _, tt := range tests {
		pos := strings.Index(tt.src, "|")
		x := SignatureAt(tt.src[:pos]+tt.src[pos+1:], pos, "AdventureWorks", cat)
		got := x.Name
		if got != "" {
			if x.Active < 0 || x.Active >= len(x.Params) {
				got += " -"
			} else {
				got += " " + x.Params[x.Active]
			}
		}
		if got != tt.want {
			t.Errorf("%s\n got %q\nwant %q", tt.src, got, tt.want)
		}
		if len(x.Need.Info)+len(x.Need.Objects) > 0 {
			t.Errorf("%s: needs %+v", tt.src, x.Need)
		}
	}
}

func TestExecParameters(t *testing.T) {
	cat := hintCatalog()
	tests := []struct{ src, want string }{
		{"EXEC dbo.uspGetOrders |", "@CustomerID @From @Count"},
		{"EXEC dbo.uspGetOrders 1, |", "@From @Count"},
		{"EXEC dbo.uspGetOrders @From = 1, |", "@CustomerID @Count"},
		{"EXEC dbo.uspGetOrders @From = 1,\n  @c|", "@Count @CustomerID"},
		{"EXEC dbo.uspGetOrders cust|", "@CustomerID"},
		{"EXEC dbo.uspGetOrders @From = |", ""},
		{"EXEC dbo.uspGetOrders 1\ncust|", ""},
		{"DECLARE @city int EXEC dbo.uspGetOrders @c|", "@Count @CustomerID"},
	}
	for _, tt := range tests {
		pos := strings.Index(tt.src, "|")
		r := Complete(tt.src[:pos]+tt.src[pos+1:], pos, "AdventureWorks", cat)
		var got []string
		for _, x := range r.Items {
			if x.Kind == SugParameter {
				got = append(got, x.Label)
				if x.Insert != x.Label+" = " {
					t.Errorf("inserts %q", x.Insert)
				}
			}
		}
		if strings.Join(got, " ") != tt.want {
			t.Errorf("%s: got %v, want %s", tt.src, got, tt.want)
		}
		if tt.want != "" && !r.Open {
			t.Errorf("%s: not open", tt.src)
		}
	}
}

func TestHover(t *testing.T) {
	cat := hintCatalog()
	tests := []struct{ src, want string }{ // kind title/alias/of/detail; | stands before the word
		{"SELECT 1 FROM Sales.|SalesOrderHeader o", "table Sales.SalesOrderHeader o  "},
		{"SELECT 1 FROM Sales.SalesOrderHeader |o", "table Sales.SalesOrderHeader o  "},
		{"SELECT 1 FROM Sales.SalesOrderHeader AS |o", "table Sales.SalesOrderHeader o  "},
		{"SELECT |o.CustomerID FROM Sales.SalesOrderHeader o", "table Sales.SalesOrderHeader o  "},
		{"SELECT o.|CustomerID FROM Sales.SalesOrderHeader o", "column CustomerID  Sales.SalesOrderHeader int"},
		{"SELECT |OrderDate FROM Sales.SalesOrderHeader o WHERE 1 = 1", "column OrderDate  Sales.SalesOrderHeader int"},
		{"SELECT TOP 5 |OrderDate FROM Sales.SalesOrderHeader", "column OrderDate  Sales.SalesOrderHeader int"},
		{"SELECT 1 AS |OrderDate FROM Sales.SalesOrderHeader", ""},
		{"SELECT 1 |OrderDate FROM Sales.SalesOrderHeader", ""},
		{"SELECT 1 FROM Sales.Customer c WHERE EXISTS (SELECT 1 FROM Sales.SalesOrderHeader o WHERE o.CustomerID = |PersonID)", "column PersonID  Sales.Customer int"},
		{"UPDATE Sales.Customer SET |PersonID = 1", "column PersonID  Sales.Customer int"},
		{"INSERT INTO Sales.Customer (|PersonID) VALUES (1)", "column PersonID  Sales.Customer int"},
		{"|SELECT 1", ""},
		{"SELECT |COUNT(*) FROM x", "function COUNT   "},
		{"SELECT dbo.|ufnTotal(1)", "scalarfunction dbo.ufnTotal   "},
		{"EXEC dbo.|uspGetOrders 1", "procedure dbo.uspGetOrders   "},
		{"EXEC |sp_help 'x'", "procedure sys.sp_help   "},
		{"EXEC dbo.uspGetOrders |@from = 1", "parameter @From  dbo.uspGetOrders date = NULL"},
		{"DROP TABLE Sales.|Customer", "table Sales.Customer   "},
		{"DECLARE |@a int = 1, @b char(5)", "variable @a   int"},
		{"DECLARE @a int = 1, @b char(5) SELECT |@b", "variable @b   char(5)"},
		{"CREATE PROC p @x date AS SELECT |@x", "parameter @x   date"},
		{"SELECT |@none", ""},
		{"DECLARE @t TABLE (a int, b date) SELECT * FROM |@t", "variable @t   TABLE a:int b:date"},
		{"CREATE TABLE |#t (a int)", "temptable #t    a:int"},
		{"SELECT 1 AS n INTO #t SELECT x.|n FROM #t x", "column n  #t "},
		{"WITH a AS (SELECT CustomerID FROM Sales.Customer) SELECT * FROM |a", "cte a    CustomerID:int"},
		{"SELECT |d.x FROM (SELECT 1 AS x) d", "derived d    x:"},
		{"SELECT |d FROM (SELECT 1 AS x) q", ""},
		{"SELECT '|abc'", ""},
	}
	for _, tt := range tests {
		pos := strings.Index(tt.src, "|")
		x := HoverAt(tt.src[:pos]+tt.src[pos+1:], pos, "AdventureWorks", cat)
		got := ""
		if x.Title != "" {
			got = fmt.Sprintf("%s %s %s %s %s", x.Kind, x.Title, x.Alias, x.Of, x.Detail)
			for _, c := range x.Columns {
				got += " " + c.Name + ":" + c.Detail
			}
		}
		if got != tt.want {
			t.Errorf("%s\n got %q\nwant %q", tt.src, got, tt.want)
		}
	}
	if x := HoverAt("SELECT * FROM Sales.SalesOrderHeader", 25, "AdventureWorks", cat); x.Rows == nil || x.Note != "Orders." || x.From != 20 || x.To != 36 || x.Object == nil {
		t.Errorf("table %+v", x)
	}
}

// Hints ask for the details of the objects they touch.
func TestHintNeed(t *testing.T) {
	cat := testCatalog()
	if x := SignatureAt("EXEC dbo.uspGetOrders ", 22, "AdventureWorks", cat); fmt.Sprint(x.Need.Info) != "[{AdventureWorks [5]}]" || x.Name != "" {
		t.Errorf("signature %+v", x)
	}
	if x := HoverAt("SELECT * FROM Sales.Customer", 22, "AdventureWorks", cat); fmt.Sprint(x.Need.Info) != "[{AdventureWorks [2]}]" || x.Title == "" {
		t.Errorf("hover %+v", x)
	}
	if r := Complete("EXEC dbo.uspGetOrders ", 22, "AdventureWorks", cat); len(r.Items) != 0 || !r.Open || len(r.Need.Info) != 1 {
		t.Errorf("list %+v", r)
	}
	cat.SetInfo("AdventureWorks", 5, ObjectDetail{Params: []Param{{Name: "@a", Type: "int"}}})
	src := "DECLARE @v int EXEC dbo.uspGetOrders "
	if r := Complete(src, len(src), "AdventureWorks", cat); len(r.Items) != 2 || r.Items[0].Label != "@a" || r.Items[1].Label != "@v" {
		t.Errorf("list after loading %+v", r)
	}
	if x := SignatureAt("EXEC dbo.uspGetOrders ", 22, "AdventureWorks", cat); x.Name == "" || len(x.Need.Info) != 0 {
		t.Errorf("after loading %+v", x)
	}
}

func TestParamDefaults(t *testing.T) {
	def := `-- the text of a module
CREATE OR ALTER PROCEDURE [dbo].[p] (@a int, @b nvarchar(50) = N'x, y', @c decimal(10,2) = -1.5 OUTPUT, @d dbo.Ids READONLY,
  @E varchar(9) = NULL OUT) WITH RECOMPILE AS
DECLARE @a2 int = 7, @b int = 9`
	if got := fmt.Sprint(ParamDefaults(def)); got != "map[@b:N'x, y' @c:-1.5 @e:NULL]" {
		t.Error(got)
	}
	if got := fmt.Sprint(ParamDefaults("CREATE FUNCTION f(@a int=3) RETURNS @t TABLE (a int) AS BEGIN RETURN END")); got != "map[@a:3]" {
		t.Error(got)
	}
	if got := ParamDefaults("CREATE VIEW v AS SELECT 1"); len(got) != 0 {
		t.Error(got)
	}
}

// Every function that the editor colors has a signature, except those
// written without parentheses.
func TestBuiltinSignatures(t *testing.T) {
	bare := map[string]bool{"CURRENT_TIMESTAMP": true, "CURRENT_USER": true, "SESSION_USER": true, "SYSTEM_USER": true}
	for _, w := range builtins {
		if _, _, ok := builtinSignature(w); !ok && !bare[w] {
			t.Errorf("no signature of %s", w)
		}
	}
	for name := range builtinSignatures {
		if words[name] == Plain {
			t.Errorf("%s is not colored", name)
		}
	}
}

func FuzzHints(f *testing.F) {
	for _, s := range []string{"EXEC dbo.uspGetOrders @a = (", "SELECT DATEADD(a,(b", "EXEC @r = ", "EXEC a..b 1,", "SELECT x.y FROM (SELECT 1 y) x", ".(", "CREATE PROC p @a int = "} {
		f.Add(s, len(s))
	}
	cat := hintCatalog()
	f.Fuzz(func(t *testing.T, src string, pos int) {
		SignatureAt(src, pos, "AdventureWorks", cat)
		if x := HoverAt(src, pos, "AdventureWorks", cat); x.From > x.To || x.To > len(src) {
			t.Fatalf("bad range %d..%d", x.From, x.To)
		}
		ParamDefaults(src)
	})
}

// Every position of the corpus, whole and as it is typed.
func TestHintsWhileTyping(t *testing.T) {
	cat := hintCatalog()
	for _, c := range readCases(t) {
		src := strings.ReplaceAll(c.body, "|", "")
		for i := 0; i <= len(src); i++ {
			if i < len(src) && !utf8.RuneStart(src[i]) {
				continue
			}
			SignatureAt(src[:i], i, "AdventureWorks", cat)
			SignatureAt(src, i, "AdventureWorks", cat)
			HoverAt(src, i, "AdventureWorks", cat)
		}
	}
}

func TestHintsAreFast(t *testing.T) {
	src, cat := bigInput()
	best := time.Hour
	for range 5 {
		t0 := time.Now()
		HoverAt(src, len(src)-5, "AdventureWorks", cat)
		best = min(best, time.Since(t0))
	}
	t.Logf("hover in %d KB: %v", len(src)>>10, best)
	if best > 250*time.Millisecond {
		t.Fatalf("too slow: %v", best)
	}
}
