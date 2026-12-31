package mssql

import (
	"strings"
	"testing"
)

func TestAgentLog(t *testing.T) {
	got := agentLog("Job 'x' : Step 1, 'Task' : Began Executing 2026-12-26 00:10:56\r\n\r\ndb: DBCC CHECKDB [SQLSTATE 01000]\r\n" +
		"Msg 8939, Sev 16, State 98, Line 1 : Table error [SQLSTATE 42000]\r\nMsg 8990, Sev 16, State 1, Line 1 : CHECKDB found 3 errors [SQLSTATE 01000]\r\n")
	if len(got) != 4 || got[1].Error || got[1].Text != "db: DBCC CHECKDB" || !got[2].Error || strings.Contains(got[2].Text, "SQLSTATE") || got[3].Error {
		t.Errorf("%+v", got)
	}
}

func TestAgentScript(t *testing.T) {
	s, err := agentScript(strings.Repeat("ž", 300), "PRINT 'it''s'", "0a")
	if err != nil || !strings.Contains(s, "N'PRINT ''it''''s'''") {
		t.Errorf("%s %v", s, err)
	}
	if _, err := agentScript("x", "DBCC CHECKDB ([a$(b)])", "0a"); err == nil {
		t.Error("a token was let through")
	}
}
