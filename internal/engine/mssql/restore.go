package mssql

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	mssqldb "github.com/microsoft/go-mssqldb"

	"godbmanager/internal/engine"
)

//go:embed queries/restore_sets.sql
var restoreSetsQuery string

var _ engine.Restorer = (*server)(nil)

// RestoreSets implements engine.Restorer.
func (s *server) RestoreSets(ctx context.Context, src engine.RestoreSource) (*engine.RestoreSets, error) {
	x, sets, err := s.restoreSets(ctx, src)
	if err != nil {
		return nil, err
	}
	for _, r := range sets {
		x.Sets = append(x.Sets, r.BackupSet)
	}
	return x, nil
}

// restoreSets reads the backups of a source, the newest first.
func (s *server) restoreSets(ctx context.Context, src engine.RestoreSource) (*engine.RestoreSets, []*restoreSet, error) {
	x := &engine.RestoreSets{Databases: []string{}, Database: src.Database, Sets: []engine.BackupSet{}}
	var sets []*restoreSet
	var err error
	if len(src.Files) > 0 {
		sets, err = s.setsOfFiles(ctx, src.Files, x)
	} else {
		sets, err = s.setsOfHistory(ctx, x)
	}
	if err != nil {
		return nil, nil, err
	}
	slices.SortStableFunc(sets, func(a, b *restoreSet) int { return strings.Compare(b.Finish, a.Finish) })
	return x, sets, nil
}

func (s *server) setsOfHistory(ctx context.Context, x *engine.RestoreSets) ([]*restoreSet, error) {
	// Also databases that are no longer there: those need it most.
	err := s.each(ctx, "", `SELECT database_name FROM msdb.dbo.backupset
 WHERE server_name = @@SERVERNAME AND type = 'D' AND database_name <> N'master'
 GROUP BY database_name ORDER BY database_name`, nil, func(scan func(...any) error) error {
		var n string
		err := scan(&n)
		x.Databases = append(x.Databases, n)
		return err
	})
	if err != nil || x.Database == "" {
		return nil, err
	}
	var sets []*restoreSet
	err = s.each(ctx, "", namesPrefix+restoreSetsQuery, []any{x.Database}, func(scan func(...any) error) error {
		r := &restoreSet{}
		var device string
		var family int
		var damaged, there, overwritten bool
		if err := scan(&r.ID, &r.Type, &r.Start, &r.Finish, &r.CopyOnly, &r.position, &r.first, &r.last, &r.base, &r.firstFork, &r.lastFork, &r.forkPoint,
			&r.checksums, &r.version, &damaged, &family, &device, &there, &overwritten); err != nil {
			return err
		}
		if n := len(sets); n > 0 && sets[n-1].ID == r.ID && sets[n-1].position == r.position { // one more file of a striped backup
			r = sets[n-1]
		} else {
			r.File = device
			sets = append(sets, r)
		}
		r.devices = append(r.devices, device)
		switch {
		case r.Problem != "":
		case damaged:
			r.Problem = "it is damaged"
		case family != 2 && family != 102:
			r.Problem = "it is not on a disk"
		case overwritten:
			r.Problem = "a later backup has overwritten the file"
		case !there:
			r.Problem = "the file is not there"
		}
		return nil
	})
	return sets, err
}

// eachMap reads rows whose columns depend on the version of the server.
func (s *server) eachMap(ctx context.Context, text string, fn func(map[string]any)) error {
	rows, err := s.meta.QueryContext(ctx, text)
	if err != nil {
		return serverError(firstError(err))
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		return err
	}
	for rows.Next() {
		v, p := make([]any, len(names)), make([]any, len(names))
		for i := range v {
			p[i] = &v[i]
		}
		if err := rows.Scan(p...); err != nil {
			return serverError(err)
		}
		m := map[string]any{}
		for i, n := range names {
			m[n] = v[i]
		}
		fn(m)
	}
	return serverErrorOrNil(firstError(rows.Err()))
}

// firstError is the reason when RESTORE ends with "terminating abnormally".
func firstError(err error) error {
	var e mssqldb.Error
	if errors.As(err, &e) && len(e.All) > 1 {
		return e.All[0]
	}
	return err
}

func mapText(m map[string]any, name string) string {
	switch v := m[name].(type) {
	case nil:
		return ""
	case []byte:
		return string(v)
	case time.Time:
		return v.Format("2006-01-02 15:04:05")
	default:
		return fmt.Sprint(v)
	}
}

func mapGUID(m map[string]any, name string) string {
	if b, ok := m[name].([]byte); ok {
		var u mssqldb.UniqueIdentifier
		if u.Scan(b) == nil {
			return strings.ToUpper(u.String())
		}
	}
	return ""
}

func mapInt(m map[string]any, name string) int { n, _ := strconv.Atoi(mapText(m, name)); return n }

func checkPath(p string) error {
	if !fullPath.MatchString(p) || strings.ContainsAny(p, "\r\n\x00") || len([]rune(p)) > 259 {
		return fmt.Errorf("Enter the whole path, as the server sees it: %s", oneLine(p))
	}
	return nil
}

func (s *server) setsOfFiles(ctx context.Context, files []string, x *engine.RestoreSets) ([]*restoreSet, error) {
	if len(files) > 200 {
		return nil, errors.New("Up to 200 files can be read at once.")
	}
	byName := map[string][]*restoreSet{}
	seen := map[string]bool{}
	for _, f := range files {
		if err := checkPath(f); err != nil {
			return nil, err
		}
		if seen[f] {
			continue
		}
		seen[f] = true
		err := s.eachMap(ctx, "RESTORE HEADERONLY FROM DISK = "+nstr(f), func(m map[string]any) {
			kind := map[int]string{1: engine.BackupFull, 2: engine.BackupLog, 5: engine.BackupDiff}[mapInt(m, "BackupType")]
			if kind == "" {
				return // of single files or filegroups
			}
			yes := func(n string) bool { b, _ := m[n].(bool); return b }
			r := &restoreSet{BackupSet: engine.BackupSet{ID: mapGUID(m, "BackupSetGUID"), Type: kind, Start: mapText(m, "BackupStartDate"),
				Finish: mapText(m, "BackupFinishDate"), File: f, CopyOnly: yes("IsCopyOnly")}, devices: []string{f}, position: mapInt(m, "Position"),
				first: mapText(m, "FirstLSN"), last: mapText(m, "LastLSN"), base: mapGUID(m, "DifferentialBaseGUID"),
				firstFork: mapGUID(m, "FirstRecoveryForkID"), lastFork: mapGUID(m, "RecoveryForkID"), forkPoint: mapText(m, "ForkPointLSN"),
				checksums: yes("HasBackupChecksums"), version: mapInt(m, "SoftwareVersionMajor")}
			if yes("IsDamaged") {
				r.Problem = "it is damaged"
			}
			name := mapText(m, "DatabaseName")
			if byName[name] == nil {
				x.Databases = append(x.Databases, name)
			}
			byName[name] = append(byName[name], r)
		})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
	}
	if len(x.Databases) == 0 {
		return nil, errors.New("There is no backup of a whole database in these files.")
	}
	if byName[x.Database] == nil {
		x.Database = x.Databases[0]
	}
	return byName[x.Database], nil
}

// ---- the plan ----

type restoreFile struct{ name, path, kind string }

// filesOf are the files of the database in a backup.
func (s *server) filesOf(ctx context.Context, r *restoreSet) (out []restoreFile, err error) {
	err = s.eachMap(ctx, "RESTORE FILELISTONLY FROM "+fromDisk(r)+" WITH FILE = "+strconv.Itoa(r.position), func(m map[string]any) {
		out = append(out, restoreFile{mapText(m, "LogicalName"), mapText(m, "PhysicalName"), mapText(m, "Type")})
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", r.File, err)
	}
	return out, nil
}

// filesInHistory are the logical names of the files in each backup of a
// database, by the id of the backup.
func (s *server) filesInHistory(ctx context.Context, db string) (map[string][]string, error) {
	out := map[string][]string{}
	return out, s.each(ctx, "", `SELECT UPPER(CONVERT(varchar(36), s.backup_set_uuid)), f.logical_name
  FROM msdb.dbo.backupset AS s JOIN msdb.dbo.backupfile AS f ON f.backup_set_id = s.backup_set_id
 WHERE s.database_name = @p1 AND s.server_name = @@SERVERNAME AND f.logical_name IS NOT NULL`, []any{db}, func(scan func(...any) error) error {
		var id, name string
		err := scan(&id, &name)
		out[id] = append(out[id], name)
		return err
	})
}

func fromDisk(r *restoreSet) string {
	d := make([]string, len(r.devices))
	for i, f := range r.devices {
		d[i] = "DISK = " + nstr(f)
	}
	return strings.Join(d, ", ")
}

// restoreTarget is the state of the server that a plan depends on.
type restoreTarget struct {
	dataPath, logPath, backupPath string
	version                       int
	exists, online, tail          bool
	access                        string            // who may be in it
	files                         map[string]string // of the target: logical name -> path
	used                          map[string]string // files of other databases, lower case -> database
}

func (s *server) restoreTarget(ctx context.Context, name string) (*restoreTarget, error) {
	x := &restoreTarget{files: map[string]string{}, used: map[string]string{}}
	info, err := s.BackupInfo(ctx)
	if err != nil {
		return nil, err
	}
	x.backupPath = info.Folder
	var data, log sql.NullString
	err = s.meta.QueryRowContext(ctx, `SELECT CAST(SERVERPROPERTY('InstanceDefaultDataPath') AS nvarchar(500)), CAST(SERVERPROPERTY('InstanceDefaultLogPath') AS nvarchar(500)),
       CAST(CAST(SERVERPROPERTY('ProductMajorVersion') AS nvarchar(10)) AS int)`).Scan(&data, &log, &x.version)
	if err != nil {
		return nil, serverError(err)
	}
	x.dataPath, x.logPath = data.String, log.String
	err = s.meta.QueryRowContext(ctx, `SELECT CAST(CASE WHEN d.state = 0 THEN 1 ELSE 0 END AS bit), CAST(CASE WHEN d.state = 0 AND d.recovery_model <> 3 AND r.last_log_backup_lsn IS NOT NULL THEN 1 ELSE 0 END AS bit), d.user_access_desc
  FROM sys.databases AS d LEFT JOIN sys.database_recovery_status AS r ON r.database_id = d.database_id WHERE d.name = @p1`, name).Scan(&x.online, &x.tail, &x.access)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, serverError(err)
	}
	x.exists = err == nil
	return x, s.each(ctx, "", `SELECT f.name, f.physical_name, d.name, CAST(CASE WHEN d.name = @p1 THEN 1 ELSE 0 END AS bit)
  FROM sys.master_files AS f JOIN sys.databases AS d ON d.database_id = f.database_id`, []any{name}, func(scan func(...any) error) error {
		var logical, path, db string
		var own bool
		err := scan(&logical, &path, &db, &own)
		if own {
			x.files[logical] = path
		} else {
			x.used[strings.ToLower(path)] = db
		}
		return err
	})
}

var notInFileName = regexp.MustCompile(`[\\/:*?"<>|]`)

// place is the default path of a file.
func (x *restoreTarget) place(target string, f restoreFile, taken map[string]bool) string {
	if p := x.files[f.name]; p != "" {
		return p // of the database that is replaced
	}
	dir, ext := x.dataPath, ".ndf"
	switch f.kind {
	case "L":
		dir, ext = x.logPath, ".ldf"
	case "S":
		ext = ""
	}
	if dir != "" && !strings.HasSuffix(dir, "/") && !strings.HasSuffix(dir, `\`) {
		dir += map[bool]string{true: "/", false: `\`}[dir[0] == '/']
	}
	base := dir + notInFileName.ReplaceAllString(target, "_")
	p := base + "_" + notInFileName.ReplaceAllString(f.name, "_") + ext
	if short := map[string]string{"D": base + ".mdf", "L": base + "_log.ldf"}[f.kind]; short != "" && !taken[strings.ToLower(short)] {
		p = short
	}
	return p
}

var restoreClock = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2}:[0-9]{2}$`)

// RestorePlan implements engine.Restorer.
func (s *server) RestorePlan(ctx context.Context, r engine.RestoreRequest) (*engine.RestorePlan, error) {
	switch {
	case r.Target == "" || r.Target != oneLine(strings.TrimSpace(r.Target)) || len([]rune(r.Target)) > 123:
		return nil, errors.New("Enter the name of the database to restore to.")
	case slices.Contains([]string{"master", "model", "msdb", "tempdb"}, strings.ToLower(r.Target)):
		return nil, errors.New("A system database cannot be replaced here.")
	}
	if r.To == engine.RestoreTime {
		if r.Time = strings.Replace(r.Time, "T", " ", 1); len(r.Time) == 16 {
			r.Time += ":00"
		}
		if _, err := time.Parse("2006-01-02 15:04:05", r.Time); err != nil || !restoreClock.MatchString(r.Time) {
			return nil, errors.New("Enter the date and time to restore to.")
		}
	}
	if len(r.Source.Files) == 0 && r.Source.Database == "" {
		return nil, errors.New("Choose where to restore from.")
	}
	_, sets, err := s.restoreSets(ctx, r.Source)
	if err != nil {
		return nil, err
	}
	chain, err := restoreChain(sets, r.To, r.Time, r.Set)
	if err != nil {
		return nil, err
	}
	t, err := s.restoreTarget(ctx, r.Target)
	if err != nil {
		return nil, err
	}
	files := make([][]restoreFile, len(chain)) // the new ones in each step
	known := map[string]bool{}
	var inHistory map[string][]string
	if len(r.Source.Files) == 0 {
		if inHistory, err = s.filesInHistory(ctx, r.Source.Database); err != nil {
			return nil, err
		}
	}
	for i, c := range chain {
		if c.version > t.version {
			return nil, errors.New("The backup was made on a newer version of SQL Server. It can only be restored on that version or a later one.")
		}
		// Reading hundreds of log backups takes minutes. The history tells
		// which of them have a file that was not there before.
		if names := inHistory[c.ID]; i > 0 && len(names) > 0 && !slices.ContainsFunc(names, func(n string) bool { return !known[n] }) {
			continue
		}
		list, err := s.filesOf(ctx, c)
		if err != nil {
			return nil, err
		}
		for _, f := range list {
			if !known[f.name] {
				known[f.name] = true
				files[i] = append(files[i], f)
			}
		}
	}
	p, err := restorePlan(r, chain, files, t)
	if err != nil {
		return nil, err
	}
	if r.To == engine.RestoreLatest && len(sets) > 0 && sets[0].Finish > chain[len(chain)-1].Finish {
		p.Warnings = append(p.Warnings, fmt.Sprintf("The last backup, of %s, cannot be used%s.", sets[0].Finish, map[bool]string{true: ": " + sets[0].Problem, false: ", because one before it is missing"}[sets[0].Problem != ""]))
	}
	return p, nil
}

func restorePlan(r engine.RestoreRequest, chain []*restoreSet, files [][]restoreFile, t *restoreTarget) (*engine.RestorePlan, error) {
	if t.exists && !r.Overwrite {
		return nil, fmt.Errorf("The database %s exists. Choose another name, or choose to replace it.", r.Target)
	}
	last := chain[len(chain)-1]
	p := &engine.RestorePlan{Reaches: last.reaches(), Replaces: t.exists, Files: []engine.RestoreFile{}}
	if r.To == engine.RestoreTime {
		p.Reaches = r.Time
	}
	taken := map[string]bool{}
	moves := make([]string, len(chain))
	for i, list := range files {
		for _, f := range list {
			to := strings.TrimSpace(r.Moves[f.name])
			if to == "" {
				to = t.place(r.Target, f, taken)
			}
			if err := checkPath(to); err != nil {
				return nil, err
			}
			key := strings.ToLower(to)
			if db := t.used[key]; db != "" {
				return nil, fmt.Errorf("The file %s belongs to the database %s.", to, db)
			}
			if taken[key] {
				return nil, fmt.Errorf("Two files would have the path %s.", to)
			}
			taken[key] = true
			p.Files = append(p.Files, engine.RestoreFile{Name: f.name, Path: to, From: f.path})
			moves[i] += ",\n         MOVE " + nstr(f.name) + " TO " + nstr(to)
		}
	}
	name, text := quoteName(r.Target), nstr(r.Target)
	tail := t.exists && r.Tail && t.tail
	if t.exists {
		p.Warnings = append(p.Warnings, fmt.Sprintf("The database %s is replaced, and its connections are ended.", r.Target))
		switch {
		case tail:
			p.Warnings = append(p.Warnings, "What is newer than the time restored to will be only in the backup of the log that is made first.")
		case r.Tail:
			p.Warnings = append(p.Warnings, "Its log cannot be backed up first: it is in SIMPLE recovery, was never backed up, or is not online. What is newer is lost.")
		default:
			p.Warnings = append(p.Warnings, "What is newer than the time restored to is lost.")
		}
	}

	var w strings.Builder
	fmt.Fprintf(&w, `-- Restore Database %s
USE master;
SET NOCOUNT ON;
SET XACT_ABORT OFF;
SET DEADLOCK_PRIORITY HIGH; -- applications that connect all the time lose
DECLARE @error int = 0, @changed int = 0; -- 1: the old database was closed, 2: the first restore began, 3: it is done
`, r.Target)
	step := func(say, body string) {
		fmt.Fprintf(&w, "IF @error = 0\nBEGIN\n    RAISERROR(N'%%s', 0, 1, %s) WITH NOWAIT;\n%s    SET @error = @@ERROR;\nEND;\n", nstr(say), body)
	}
	with := func(c *restoreSet) string {
		x := "FILE = " + strconv.Itoa(c.position)
		if c.checksums {
			x += ", CHECKSUM"
		}
		return x
	}
	if r.Verify {
		w.WriteString("\n-- Read every file before anything is changed.\n")
		for _, c := range chain {
			step("Check "+c.File, "    RESTORE VERIFYONLY FROM "+fromDisk(c)+" WITH "+with(c)+";\n")
		}
	}
	if t.exists {
		w.WriteString("\n-- The database that is replaced.\n")
		if t.online {
			step("End the connections to "+r.Target, "    USE "+name+"; -- so that the one connection it lets in is this one\n    ALTER DATABASE "+name+" SET SINGLE_USER WITH ROLLBACK IMMEDIATE;\n")
			w.WriteString("IF @error = 0 SET @changed = 1;\n")
		}
		if tail {
			sep := `\`
			if strings.HasPrefix(t.backupPath, "/") {
				sep = "/"
			}
			fmt.Fprintf(&w, "DECLARE @tail nvarchar(400) = %s + CONVERT(nvarchar(8), GETDATE(), 112) + N'_' + REPLACE(CONVERT(nvarchar(12), GETDATE(), 114), N':', N'') + N'.trn';\n",
				nstr(strings.TrimRight(t.backupPath, sep)+sep+notInFileName.ReplaceAllString(r.Target, "_")+"_TAIL_"))
			step("Back up the end of the log", "    RAISERROR(N'to %s', 0, 1, @tail) WITH NOWAIT;\n    USE master;\n    BACKUP LOG "+name+" TO DISK = @tail WITH NORECOVERY, CHECKSUM;\n")
		}
	}
	w.WriteString("\n-- The backups, in their order.\n")
	for i, c := range chain {
		what, more := "DATABASE", ""
		if c.Type == engine.BackupLog {
			what = "LOG"
			if r.To == engine.RestoreTime {
				more = ", STOPAT = '" + strings.Replace(r.Time, " ", "T", 1) + "'"
			}
		}
		if i == 0 && t.exists {
			more += ", REPLACE"
		}
		body := ""
		if i == 0 {
			body = "    SET @changed = 2;\n"
		}
		if i == 0 && t.exists {
			body += "    USE master;\n"
		}
		body += "    RESTORE " + what + " " + name + " FROM " + fromDisk(c) + "\n    WITH " + with(c) + ", NORECOVERY" + more + moves[i] + ";\n"
		step(fmt.Sprintf("Restore the %s backup of %s", map[string]string{engine.BackupFull: "full", engine.BackupDiff: "differential", engine.BackupLog: "log"}[c.Type], c.Finish), body)
		if i == 0 {
			w.WriteString("IF @error = 0 SET @changed = 3;\n")
		}
		p.Steps = append(p.Steps, c.BackupSet)
	}
	if !r.NoRecovery {
		step("Bring it online", "    RESTORE DATABASE "+name+" WITH RECOVERY;\n")
	}
	w.WriteString("\nUSE master;\nIF @error <> 0\nBEGIN\n")
	if t.exists && t.online {
		fmt.Fprintf(&w, `    IF @changed IN (1, 2) -- the old database comes back, unless the restore had begun to write over it
    BEGIN
        IF DATABASEPROPERTYEX(%[1]s, 'Status') = N'RESTORING'
            RESTORE DATABASE %[2]s WITH RECOVERY;
        IF DATABASEPROPERTYEX(%[1]s, 'Status') = N'ONLINE'
        BEGIN
%[3]s        END;
    END;
`, text, name, letIn(r.Target, t.access, "            "))
	}
	fmt.Fprintf(&w, `    IF @changed = 3 OR @changed > 0 AND DATABASEPROPERTYEX(%[1]s, 'Status') <> N'ONLINE'
        RAISERROR(N'Restore of %%s failed. The database is not usable: restore it again, or drop it. Dropping it can leave its files on the disk.', 16, 1, %[1]s);
    ELSE
        RAISERROR(N'Restore of %%s failed. Nothing was restored.', 16, 1, %[1]s);
END
ELSE
    RAISERROR(N'%%s: %[2]s', 0, 1, %[1]s) WITH NOWAIT;
`, text, map[bool]string{true: "restored, and waits for more backups (NORECOVERY).", false: "restored."}[r.NoRecovery])
	p.Script = w.String()
	return p, nil
}
