package tsql

import (
	"strings"
	"unicode/utf8"
)

// Class is what the editor colors a token as. The colors follow SSMS:
// keywords blue, operator words gray, built-in functions and @@ globals
// magenta, strings red, comments green.
type Class uint8

const (
	Plain     Class = iota
	Keyword         // SELECT, FROM, int, nvarchar ...
	Operator        // AND, OR, NOT, IN, LIKE, NULL, JOIN ... and punctuation
	Function        // COUNT, GETDATE, ISNULL ...
	StringLit       // '...', N'...'
	Comment         // -- and /* */
	NumberLit       // 12, 1.5, 0x1F
	Variable        // @name
	Global          // @@ROWCOUNT
	SysProc         // sp_..., xp_... (SSMS shows them dark red)
	TempTable       // #name, ##name; SSMS leaves them plain
)

// Span is a colored run of the source. Start and End count UTF-16 code
// units, so the browser can use them as string indexes directly.
type Span struct {
	Start, End int
	Class      Class
}

// Highlight lexes src and returns the colored spans, in order and without
// overlap. Plain text and whitespace are left out.
func Highlight(src string) []Span {
	toks := Lex(src)
	spans := make([]Span, 0, len(toks)/2)
	bytePos, unitPos := 0, 0
	units := func(to int) int { // advance the UTF-16 cursor to byte offset to
		for bytePos < to {
			r, n := utf8.DecodeRuneInString(src[bytePos:])
			bytePos += n
			if r >= 0x10000 {
				unitPos += 2
			} else {
				unitPos++
			}
		}
		return unitPos
	}
	prev := -1 // index of the previous token that is not whitespace/comment
	for i, t := range toks {
		c := classify(src, toks, i, prev)
		switch t.Kind {
		case Whitespace, Newline, LineComment, BlockComment:
		default:
			prev = i
		}
		if c == Plain {
			continue
		}
		start := units(t.Start)
		end := units(t.End)
		if n := len(spans); n > 0 && spans[n-1].Class == c && spans[n-1].End == start {
			spans[n-1].End = end
			continue
		}
		spans = append(spans, Span{start, end, c})
	}
	return spans
}

func classify(src string, toks []Token, i, prev int) Class {
	t := toks[i]
	switch t.Kind {
	case LineComment, BlockComment:
		return Comment
	case String:
		return StringLit
	case Number:
		return NumberLit
	case Punct:
		if t.Text(src) == "." {
			return Plain
		}
		return Operator
	case QuotedIdent:
		if strings.HasPrefix(t.Text(src)[1:], "#") {
			return TempTable
		}
		return Plain
	case Word:
	default:
		return Plain
	}
	w := t.Text(src)
	switch {
	case strings.HasPrefix(w, "@@"):
		return Global
	case w[0] == '@':
		return Variable
	case w[0] == '#':
		return TempTable
	}
	// After a dot it is a member name (t.Status, sys.objects), not a keyword.
	if prev >= 0 && toks[prev].Kind == Punct && toks[prev].Text(src) == "." {
		return Plain
	}
	u := strings.ToUpper(w)
	if c, ok := words[u]; ok {
		return c
	}
	if strings.HasPrefix(u, "SP_") || strings.HasPrefix(u, "XP_") {
		return SysProc
	}
	return Plain
}

// IsKeyword reports whether w is a T-SQL keyword or data type name.
func IsKeyword(w string) bool { return words[strings.ToUpper(w)] == Keyword }

var words = func() map[string]Class {
	m := map[string]Class{}
	add := func(c Class, list string) {
		for _, w := range strings.Fields(list) {
			m[strings.ToUpper(w)] = c
		}
	}
	// Reserved keywords (docs: "Reserved keywords (Transact-SQL)") and the
	// common non-reserved ones SSMS also colors, plus data types.
	add(Keyword, `ADD ALTER AS ASC AUTHORIZATION BACKUP BEGIN BREAK BROWSE BULK BY CASCADE CASE
		CHECK CHECKPOINT CLOSE CLUSTERED COLUMN COMMIT COMPUTE CONSTRAINT CONTAINS CONTAINSTABLE
		CONTINUE CREATE CURRENT CURSOR DATABASE DBCC DEALLOCATE DECLARE DEFAULT DELETE DENY DESC
		DISK DISTINCT DISTRIBUTED DOUBLE DROP DUMP ELSE END ERRLVL ESCAPE EXCEPT EXEC EXECUTE EXIT
		EXTERNAL FETCH FILE FILLFACTOR FOR FOREIGN FREETEXT FREETEXTTABLE FROM FUNCTION GOTO GRANT
		GROUP HAVING HOLDLOCK IDENTITY IDENTITY_INSERT IDENTITYCOL IF INDEX INSERT INTERSECT INTO
		KEY KILL LINENO LOAD MERGE NATIONAL NOCHECK NONCLUSTERED OF OFF OFFSETS ON OPEN
		OPENDATASOURCE OPENQUERY OPENROWSET OPENXML OPTION ORDER OVER PERCENT PLAN PRECISION
		PRIMARY PRINT PROC PROCEDURE PUBLIC RAISERROR READ READTEXT RECONFIGURE REFERENCES
		REPLICATION RESTORE RESTRICT RETURN REVERT REVOKE ROLLBACK ROWCOUNT ROWGUIDCOL RULE SAVE
		SCHEMA SECURITYAUDIT SELECT SEMANTICKEYPHRASETABLE SEMANTICSIMILARITYDETAILSTABLE
		SEMANTICSIMILARITYTABLE SET SETUSER SHUTDOWN STATISTICS TABLE TABLESAMPLE TEXTSIZE THEN TO
		TOP TRAN TRANSACTION TRIGGER TRUNCATE TSEQUAL UNION UNIQUE UPDATE UPDATETEXT USE
		VALUES VARYING VIEW WAITFOR WHEN WHERE WHILE WITH WITHIN WRITETEXT
		AFTER ALWAYS APPLY AT CALLER CATCH COMMITTED CONCAT_NULL_YIELDS_NULL DATA_COMPRESSION
		DELAY ENCRYPTION FAST FIRST FOLLOWING FORWARD_ONLY GENERATED GO HIDDEN IGNORE_DUP_KEY
		INCLUDE INSTEAD ISOLATION LEVEL LOCAL LOGIN MATCHED NEXT NOCOUNT NOLOCK NOWAIT
		OFFSET ONLY OUTPUT OWNER PAD_INDEX PARTITION PERIOD PRECEDING QUOTED_IDENTIFIER ANSI_NULLS
		ANSI_PADDING ANSI_WARNINGS ARITHABORT XACT_ABORT RANGE READONLY RECOMPILE REPEATABLE
		RETURNS ROW ROWS SCHEMABINDING SEQUENCE SERIALIZABLE SNAPSHOT SOURCE START STATIC
		SYSTEM_TIME SYSTEM_VERSIONING TARGET THROW TIES TRY UNBOUNDED UNCOMMITTED USER VALUE
		ROLE SYNONYM TYPE ENABLE DISABLE COLUMNSTORE XMLNAMESPACES PERSISTED SPARSE FILESTREAM
		HISTORY_TABLE HISTORY_RETENTION_PERIOD DAYS WEEKS MONTHS YEARS INFINITE
		STATISTICS_NORECOMPUTE ALLOW_ROW_LOCKS ALLOW_PAGE_LOCKS OPTIMIZE_FOR_SEQUENTIAL_KEY
		TEXTIMAGE_ON NOT_FOR_REPLICATION MARK RAW AUTO PATH ELEMENTS ROOT JSON XML
		bigint binary bit char cursor date datetime datetime2 datetimeoffset decimal float
		geography geometry hierarchyid image int money nchar ntext numeric nvarchar real
		smalldatetime smallint smallmoney sql_variant sysname text time timestamp tinyint
		uniqueidentifier varbinary varchar rowversion`)
	add(Operator, `ALL AND ANY BETWEEN CROSS EXISTS FULL IN INNER IS JOIN LEFT LIKE NOT NULL OR
		OUTER PIVOT RIGHT SOME UNPIVOT`)
	add(Function, `ABS ACOS APP_NAME APPROX_COUNT_DISTINCT ASCII ASIN ATAN ATN2 AVG CAST CEILING
		CHAR CHARINDEX CHECKSUM CHECKSUM_AGG CHOOSE COALESCE COL_LENGTH COL_NAME COMPRESS CONCAT
		CONCAT_WS CONVERT COS COT COUNT COUNT_BIG CUME_DIST CURRENT_TIMESTAMP CURRENT_USER
		CURSOR_STATUS DATALENGTH DATEADD DATEDIFF DATEDIFF_BIG DATEFROMPARTS DATENAME DATEPART
		DATETIME2FROMPARTS DATETIMEFROMPARTS DAY DB_ID DB_NAME DECOMPRESS DEGREES DENSE_RANK
		DIFFERENCE EOMONTH ERROR_LINE ERROR_MESSAGE ERROR_NUMBER ERROR_PROCEDURE ERROR_SEVERITY
		ERROR_STATE EXP FIRST_VALUE FLOOR FORMAT FORMATMESSAGE GETDATE GETUTCDATE GREATEST
		GROUPING GROUPING_ID HASHBYTES HOST_NAME IIF INDEX_COL ISDATE ISJSON ISNULL ISNUMERIC
		JSON_MODIFY JSON_QUERY JSON_VALUE LAG LAST_VALUE LEAD LEAST LEN LOG LOG10 LOWER LTRIM MIN
		MONTH NCHAR NEWID NEWSEQUENTIALID NTILE NULLIF OBJECT_DEFINITION OBJECT_ID OBJECT_NAME
		OBJECT_SCHEMA_NAME OBJECTPROPERTY OBJECTPROPERTYEX OPENJSON PARSE PATINDEX PERCENT_RANK
		PERCENTILE_CONT PERCENTILE_DISC PI POWER QUOTENAME RADIANS RAND RANK REPLACE REPLICATE
		REVERSE ROUND ROW_NUMBER RTRIM SCHEMA_ID SCHEMA_NAME SCOPE_IDENTITY SERVERPROPERTY
		SESSION_USER SESSIONPROPERTY SIGN SIN SOUNDEX SPACE SQRT SQUARE STDEV STDEVP STR
		STRING_AGG STRING_ESCAPE STRING_SPLIT STUFF SUBSTRING SUM SUSER_ID SUSER_NAME SUSER_SNAME
		SWITCHOFFSET SYSDATETIME SYSDATETIMEOFFSET SYSTEM_USER SYSUTCDATETIME TAN TIMEFROMPARTS
		TODATETIMEOFFSET TRANSLATE TRIM TRY_CAST TRY_CONVERT TRY_PARSE MAX TYPE_ID TYPE_NAME UNICODE UPPER
		USER_ID USER_NAME VAR VARP XACT_STATE YEAR DATABASEPROPERTYEX FILEGROUP_NAME FILE_NAME
		HAS_PERMS_BY_NAME IS_MEMBER IS_SRVROLEMEMBER ORIGINAL_LOGIN PERMISSIONS CONTEXT_INFO
		SESSION_CONTEXT DATE_BUCKET DATETRUNC GENERATE_SERIES STRING_SPLIT`)
	return m
}()
