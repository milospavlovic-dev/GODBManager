package tsql

import "strings"

// reserved holds the reserved keywords (docs: "Reserved keywords
// (Transact-SQL)"). A name equal to one of them must be quoted, and a bare
// one is never a name or an alias.
var reserved = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`ADD ALL ALTER AND ANY AS ASC AUTHORIZATION BACKUP BEGIN BETWEEN BREAK
		BROWSE BULK BY CASCADE CASE CHECK CHECKPOINT CLOSE CLUSTERED COALESCE COLLATE COLUMN COMMIT COMPUTE
		CONSTRAINT CONTAINS CONTAINSTABLE CONTINUE CONVERT CREATE CROSS CURRENT CURRENT_DATE CURRENT_TIME
		CURRENT_TIMESTAMP CURRENT_USER CURSOR DATABASE DBCC DEALLOCATE DECLARE DEFAULT DELETE DENY DESC DISK
		DISTINCT DISTRIBUTED DOUBLE DROP DUMP ELSE END ERRLVL ESCAPE EXCEPT EXEC EXECUTE EXISTS EXIT EXTERNAL
		FETCH FILE FILLFACTOR FOR FOREIGN FREETEXT FREETEXTTABLE FROM FULL FUNCTION GOTO GRANT GROUP HAVING
		HOLDLOCK IDENTITY IDENTITY_INSERT IDENTITYCOL IF IN INDEX INNER INSERT INTERSECT INTO IS JOIN KEY KILL
		LEFT LIKE LINENO LOAD MERGE NATIONAL NOCHECK NONCLUSTERED NOT NULL NULLIF OF OFF OFFSETS ON OPEN
		OPENDATASOURCE OPENQUERY OPENROWSET OPENXML OPTION OR ORDER OUTER OVER PERCENT PIVOT PLAN PRECISION
		PRIMARY PRINT PROC PROCEDURE PUBLIC RAISERROR READ READTEXT RECONFIGURE REFERENCES REPLICATION RESTORE
		RESTRICT RETURN REVERT REVOKE RIGHT ROLLBACK ROWCOUNT ROWGUIDCOL RULE SAVE SCHEMA SECURITYAUDIT SELECT
		SEMANTICKEYPHRASETABLE SEMANTICSIMILARITYDETAILSTABLE SEMANTICSIMILARITYTABLE SESSION_USER SET SETUSER
		SHUTDOWN SOME STATISTICS SYSTEM_USER TABLE TABLESAMPLE TEXTSIZE THEN TO TOP TRAN TRANSACTION TRIGGER
		TRUNCATE TRY_CONVERT TSEQUAL UNION UNIQUE UNPIVOT UPDATE UPDATETEXT USE USER VALUES VARYING VIEW
		WAITFOR WHEN WHERE WHILE WITH WITHIN WRITETEXT`) {
		m[w] = true
	}
	return m
}()

// QuoteIfNeeded returns name as it must be written in a script: in brackets
// only when it is not a regular identifier or is a reserved keyword.
func QuoteIfNeeded(name string) string {
	ok := name != "" && !reserved[strings.ToUpper(name)]
	for i, r := range name {
		switch {
		case r == '_' || r == '#' || r|0x20 >= 'a' && r|0x20 <= 'z' || r >= 0x80 && !isWideSpace(r):
		case i > 0 && (r >= '0' && r <= '9' || r == '$' || r == '@'):
		default:
			ok = false
		}
	}
	if ok {
		return name
	}
	return "[" + strings.ReplaceAll(name, "]", "]]") + "]"
}

// unquote gives the name inside [..] or "..", or the word itself.
func unquote(s string) string {
	if s == "" || s[0] != '[' && s[0] != '"' {
		return s
	}
	closing := "]"
	if s[0] == '"' {
		closing = `"`
	}
	return strings.ReplaceAll(strings.TrimSuffix(s[1:], closing), closing+closing, closing)
}
