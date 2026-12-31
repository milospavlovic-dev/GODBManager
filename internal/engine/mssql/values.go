package mssql

import (
	"database/sql"
	"encoding/hex"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	mssqldb "github.com/microsoft/go-mssqldb"
)

// Grid limits, as SSMS Query Results > Results to Grid defaults.
const (
	maxNonXMLChars = 65535
	maxXMLChars    = 2 * 1024 * 1024
)

// colFormat turns driver values of one column into SSMS-like display strings.
type colFormat struct {
	typ   string // DatabaseTypeName, upper case
	scale int    // fractional seconds digits for time types
	full  bool   // do not cut long values (the query already did)
}

func newColFormat(t *sql.ColumnType) colFormat {
	f := colFormat{typ: strings.ToUpper(t.DatabaseTypeName()), scale: 7}
	if _, s, ok := t.DecimalSize(); ok {
		f.scale = int(s)
	}
	return f
}

func (f colFormat) format(v any) *string {
	if v == nil {
		return nil
	}
	var s string
	switch x := v.(type) {
	case string:
		s = x
	case []byte:
		s = f.bytes(x)
	case bool:
		s = "0"
		if x {
			s = "1"
		}
	case int64:
		s = strconv.FormatInt(x, 10)
	case float64:
		bits := 64
		if f.typ == "REAL" {
			bits = 32
		}
		s = formatFloat(x, bits)
	case time.Time:
		s = f.time(x)
	default:
		s = fmt.Sprint(x)
	}
	if f.full {
		return &s
	}
	return truncate(s, f.typ)
}

var variantNumber = regexp.MustCompile(`^-?[0-9]{1,38}(\.[0-9]{1,38})?$`)

func (f colFormat) bytes(b []byte) string {
	switch f.typ {
	case "DECIMAL", "NUMERIC", "MONEY", "SMALLMONEY":
		return string(b)
	case "SQL_VARIANT":
		// The driver gives decimal and money as text, binary as it is, and
		// does not say which of them it was.
		if variantNumber.Match(b) {
			return string(b)
		}
	case "UNIQUEIDENTIFIER":
		var u mssqldb.UniqueIdentifier
		if err := u.Scan(b); err == nil {
			return u.String()
		}
	}
	// binary, varbinary, image, rowversion, hierarchyid, geography, geometry
	if !f.full && len(b) > maxNonXMLChars/2 {
		b = b[:maxNonXMLChars/2] // truncate cuts it there
	}
	return "0x" + strings.ToUpper(hex.EncodeToString(b))
}

// formatFloat writes a float as SSMS does: all digits up to 15 (real: 7)
// places before the point, then with an exponent.
func formatFloat(x float64, bits int) string {
	limit := 1e15
	if bits == 32 {
		limit = 1e7
	}
	if a := math.Abs(x); a >= 1e-4 && a < limit {
		return strconv.FormatFloat(x, 'f', -1, bits)
	}
	return strings.ToUpper(strconv.FormatFloat(x, 'g', -1, bits))
}

func (f colFormat) time(t time.Time) string {
	switch f.typ {
	case "DATE":
		return t.Format("2006-01-02")
	case "TIME":
		return t.Format("15:04:05") + frac(t, f.scale)
	case "SMALLDATETIME":
		return t.Format("2006-01-02 15:04:05")
	case "DATETIME":
		return t.Format("2006-01-02 15:04:05.000")
	case "DATETIMEOFFSET":
		return t.Format("2006-01-02 15:04:05") + frac(t, f.scale) + t.Format(" -07:00")
	default: // DATETIME2
		return t.Format("2006-01-02 15:04:05") + frac(t, f.scale)
	}
}

// frac formats fractional seconds with exactly scale digits (0..7).
func frac(t time.Time, scale int) string {
	if scale <= 0 {
		return ""
	}
	if scale > 7 {
		scale = 7
	}
	digits := fmt.Sprintf("%07d", t.Nanosecond()/100)
	return "." + digits[:scale]
}

func truncate(s, typ string) *string {
	limit := maxNonXMLChars
	if typ == "XML" {
		limit = maxXMLChars
	}
	if len(s) > limit {
		n := 0
		for i := range s {
			if n++; n > limit {
				s = strings.Clone(s[:i]) // not the whole value kept in memory
				break
			}
		}
	}
	return &s
}

// kindOf gives engine.Column.Kind of a type.
func kindOf(typ string) string {
	switch typ {
	case "TINYINT", "SMALLINT", "INT", "BIGINT", "DECIMAL", "NUMERIC", "MONEY", "SMALLMONEY", "REAL", "FLOAT":
		return "number"
	case "BIT":
		return "bool"
	case "DATE", "TIME", "DATETIMEOFFSET":
		return strings.ToLower(typ)
	case "SMALLDATETIME", "DATETIME", "DATETIME2":
		return "datetime"
	}
	return ""
}

// typeDecl renders a column type the way SSMS shows it: nvarchar(50),
// varbinary(max), decimal(18,2), datetime2(7).
func typeDecl(t *sql.ColumnType) string {
	name := strings.ToLower(t.DatabaseTypeName())
	switch name {
	case "varchar", "nvarchar", "char", "nchar", "varbinary", "binary":
		if n, ok := t.Length(); ok {
			if n <= 0 || n > 8000 {
				return name + "(max)"
			}
			return fmt.Sprintf("%s(%d)", name, n)
		}
	case "decimal", "numeric":
		if p, s, ok := t.DecimalSize(); ok {
			return fmt.Sprintf("%s(%d,%d)", name, p, s)
		}
	case "datetime2", "time", "datetimeoffset":
		if _, s, ok := t.DecimalSize(); ok {
			return fmt.Sprintf("%s(%d)", name, s)
		}
	}
	return name
}
