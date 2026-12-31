package mssql

import (
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

// hist is a history: f1 l1 l2 d1 l3 f2 l4, all of one fork, an hour apart.
func hist() map[string]*restoreSet {
	m := map[string]*restoreSet{}
	add := func(id, kind, hour, first, last, base string) {
		m[id] = &restoreSet{BackupSet: engine.BackupSet{ID: id, Type: kind, Start: "2026-01-01 " + hour + ":00:00", Finish: "2026-01-01 " + hour + ":00:05", File: "/" + id}, devices: []string{"/" + id},
			position: 1, first: first, last: last, base: base, firstFork: "A", lastFork: "A"}
	}
	add("f1", "full", "01", "90", "100", "")
	add("l1", "log", "02", "80", "200", "")
	add("l2", "log", "03", "200", "300", "")
	add("d1", "diff", "04", "340", "350", "f1")
	add("l3", "log", "05", "300", "400", "")
	add("f2", "full", "06", "450", "1000", "")
	add("l4", "log", "07", "400", "2000", "")
	return m
}

func TestRestoreChain(t *testing.T) {
	fork := func(m map[string]*restoreSet) {
		m["l9"] = &restoreSet{BackupSet: engine.BackupSet{ID: "l9", Type: "log", Start: "2026-01-01 09:00:00", Finish: "2026-01-01 09:00:05"},
			first: "300", last: "5000", firstFork: "A", lastFork: "B", forkPoint: "380"}
	}
	for name, c := range map[string]struct {
		to, at, id string
		change     func(map[string]*restoreSet)
		want       string // "!" and a part of the error
	}{
		"latest":               {to: "latest", want: "f2 l4"},
		"latest, full gone":    {to: "latest", change: func(m map[string]*restoreSet) { m["f2"].Problem = "x" }, want: "f1 d1 l3 l4"},
		"no diff either":       {to: "latest", change: func(m map[string]*restoreSet) { m["f2"].Problem = "x"; m["d1"].Problem = "x" }, want: "f1 l1 l2 l3 l4"},
		"log gone":             {to: "latest", change: func(m map[string]*restoreSet) { m["l4"].Problem = "x" }, want: "f2"},
		"nothing":              {to: "latest", change: func(m map[string]*restoreSet) { m["f1"].Problem = "x"; m["f2"].Problem = "x" }, want: "!no full backup"},
		"time in l2":           {to: "time", at: "2026-01-01 02:30:00", want: "f1 l1 l2"},
		"time in l3":           {to: "time", at: "2026-01-01 04:30:00", want: "f1 d1 l3"},
		"time in l4, before f": {to: "time", at: "2026-01-01 05:30:00", want: "f1 d1 l3 l4"},
		"time too late":        {to: "time", at: "2026-01-01 08:00:00", want: "!go up to 2026-01-01 07:00:00"},
		"time too early":       {to: "time", at: "2026-01-01 00:30:00", want: "!no full backup from before"},
		"set full":             {to: "set", id: "f1", want: "f1"},
		"set diff":             {to: "set", id: "d1", want: "f1 d1"},
		"set log":              {to: "set", id: "l2", want: "f1 l1 l2"},
		"set, gap":             {to: "set", id: "l2", change: func(m map[string]*restoreSet) { m["l1"].Problem = "x" }, want: "!not all there"},
		"set gone":             {to: "set", id: "l2", change: func(m map[string]*restoreSet) { m["l2"].Problem = "the file is not there" }, want: "!the file is not there"},
		"set unknown":          {to: "set", id: "zz", want: "!Choose the backup"},
		"logs in one second":   {to: "set", id: "l2", change: func(m map[string]*restoreSet) { m["l2"].Start, m["l2"].Finish = m["l1"].Start, m["l1"].Finish }, want: "f1 l1 l2"},
		// After a restore to an earlier time the log has a new fork, with the
		// same numbers in it.
		"other fork": {to: "latest", change: func(m map[string]*restoreSet) { m["l4"].firstFork, m["l4"].lastFork = "B", "B" }, want: "f2"},
		// Restored to within l3, and gone on from there: l3 and l4 are of the
		// abandoned way, but still a way to their own time.
		"way after a fork": {to: "latest", change: fork, want: "f1 d1 l9"},
		"abandoned way":    {to: "set", id: "l4", change: fork, want: "f2 l4"},
	} {
		m := hist()
		if c.change != nil {
			c.change(m)
		}
		var sets []*restoreSet
		for _, id := range []string{"l4", "f1", "d1", "l2", "l1", "f2", "l3"} {
			sets = append(sets, m[id])
		}
		if m["l9"] != nil {
			sets = append(sets, m["l9"])
		}
		got, err := restoreChain(sets, c.to, c.at, c.id)
		if want, bad := strings.CutPrefix(c.want, "!"); bad {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %v, want %q", name, err, want)
			}
			continue
		}
		var ids []string
		for _, s := range got {
			ids = append(ids, s.ID)
		}
		if s := strings.Join(ids, " "); err != nil || s != c.want {
			t.Errorf("%s: %s %v, want %s", name, s, err, c.want)
		}
	}
	if !lsnLess("9", "10") || lsnLess("10", "9") || lsnLess("010", "10") {
		t.Error("lsnLess")
	}
}

func TestRestorePlanScript(t *testing.T) {
	m := hist()
	chain := []*restoreSet{m["f1"], m["l1"]}
	files := [][]restoreFile{{{"data", `C:\old\a.mdf`, "D"}, {"more", `C:\old\b.ndf`, "D"}, {"log", `C:\old\a.ldf`, "L"}}, {{"later", `C:\old\c.ndf`, "D"}}}
	target := func() *restoreTarget {
		return &restoreTarget{dataPath: `D:\data\`, logPath: `L:\log`, backupPath: `B:\bak`, files: map[string]string{}, used: map[string]string{`d:\data\used.mdf`: "other"}}
	}
	r := engine.RestoreRequest{To: engine.RestoreTime, Time: "2026-01-01 01:30:00", Target: "x:y's"}
	p, err := restorePlan(r, chain, files, target())
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{`MOVE N'data' TO N'D:\data\x_y''s.mdf'`, `MOVE N'more' TO N'D:\data\x_y''s_more.ndf'`, `MOVE N'log' TO N'L:\log\x_y''s_log.ldf'`,
		"STOPAT = '2026-01-01T01:30:00',\n         MOVE N'later' TO", "RESTORE DATABASE [x:y's] WITH RECOVERY"} {
		if !strings.Contains(p.Script, w) {
			t.Errorf("no %q in\n%s", w, p.Script)
		}
	}
	for _, w := range []string{"REPLACE", "SINGLE_USER", "BACKUP LOG", "VERIFYONLY"} {
		if strings.Contains(p.Script, w) {
			t.Errorf("%q in\n%s", w, p.Script)
		}
	}
	// One that is there must be replaced on purpose.
	old := target()
	old.exists, old.online, old.tail, old.files = true, true, true, map[string]string{"data": `E:\mine.mdf`}
	if _, err := restorePlan(r, chain, files, old); err == nil {
		t.Error("replaced without a word")
	}
	r.Overwrite, r.Tail, r.Verify, r.NoRecovery = true, true, true, true
	p, err = restorePlan(r, chain, files, old)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Replaces || strings.Count(p.Script, ", REPLACE,") != 1 || !strings.Contains(p.Script, `MOVE N'data' TO N'E:\mine.mdf'`) ||
		strings.Contains(p.Script, "Bring it online") {
		t.Errorf("replace:\n%s", p.Script)
	}
	at := -1
	for _, w := range []string{"VERIFYONLY", "SINGLE_USER", "BACKUP LOG", "RESTORE DATABASE [x:y's] FROM"} {
		i := strings.Index(p.Script, w)
		if i <= at {
			t.Errorf("%s is not in its place", w)
		}
		at = i
	}
	for name, moves := range map[string]map[string]string{
		"file of another database": {"data": `D:\DATA\used.mdf`}, "same path": {"data": `D:\a`, "log": `d:\A`}, "relative": {"data": "a.mdf"},
	} {
		r.Moves = moves
		if _, err := restorePlan(r, chain, files, old); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
