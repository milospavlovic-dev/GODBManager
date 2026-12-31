package mssql

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"regexp"
	"strings"

	"godbmanager/internal/engine"
)

// The backup task (ADR-0019 §4): one new file for each database.

//go:embed queries/backup_info.sql
var backupInfo string

var _ engine.BackupInformer = (*server)(nil)

// fullPath is a path from the root, of Windows, a share or Linux. A relative
// one would silently go below the default folder of the server.
var fullPath = regexp.MustCompile(`^([A-Za-z]:\\|\\\\[^\\]|/)`)

// backupFolder checks a folder and gives it without the separator at its end.
func backupFolder(text string) (folder, sep string, err error) {
	folder = strings.TrimSpace(text)
	switch {
	case folder == "":
		return "", "", errors.New("Enter the folder for the backups.")
	case !fullPath.MatchString(folder) || strings.ContainsAny(folder, "\r\n\x00"):
		return "", "", errors.New("Enter the whole path of the folder, as the server sees it.")
	case len([]rune(folder)) > 200:
		return "", "", errors.New("The path of the folder is too long.")
	}
	sep = `\`
	if folder[0] == '/' {
		sep = "/"
	}
	return strings.TrimRight(folder, sep), sep, nil
}

// backupOne makes one backup of @db in @folder and sets @error.
func backupOne(what, kind, ext, sep string, with []string, o engine.BackupOptions) string {
	var b strings.Builder
	// With milliseconds: a second backup in the same second would go into the
	// same file.
	b.WriteString("    SET @file = @folder + N'" + sep + "' + @name + N'_" + kind + `_' + CONVERT(nvarchar(8), @start, 112)
              + N'_' + REPLACE(REPLACE(CONVERT(nvarchar(12), @start, 114), N':', N''), N'.', N'') + N'.` + ext + `';
    RAISERROR(N'%s: to %s', 0, 1, @db, @file) WITH NOWAIT;
`)
	b.WriteString("    BACKUP " + what + " @db TO DISK = @file")
	if len(with) > 0 {
		b.WriteString("\n      WITH " + strings.Join(with, ", "))
	}
	b.WriteString(`;
    SET @error = @@ERROR;
    IF @error = 0
    BEGIN
        SET @size = (SELECT TOP (1) COALESCE(compressed_backup_size, backup_size) / 1048576
                       FROM msdb.dbo.backupset WHERE database_name = @db ORDER BY backup_set_id DESC);
        RAISERROR(N'%s: %I64d MB', 0, 1, @db, @size) WITH NOWAIT;
`)
	if o.Verify {
		b.WriteString("        RESTORE VERIFYONLY FROM DISK = @file")
		if o.Checksum {
			b.WriteString(" WITH CHECKSUM")
		}
		b.WriteString(";\n        SET @error = @@ERROR;\n")
	}
	b.WriteString("    END;\n")
	return b.String()
}

func backupScript(t engine.Task) (string, error) {
	o := t.Backup
	kind, ext, skip := "", "bak", ""
	switch o.Type {
	case engine.BackupFull:
		kind = "FULL"
		if !o.CopyOnly {
			skip = skipSecondary
		}
	case engine.BackupDiff:
		kind = "DIFF"
		skip = "            WHEN d.name = N'master' THEN N'master can only have a full backup'\n" + skipSecondary
	case engine.BackupLog:
		kind, ext = "LOG", "trn"
		skip = "            WHEN d.recovery_model = 3 THEN N'the recovery model is SIMPLE, so there is no log backup'\n"
	default:
		return "", errors.New("Choose the type of the backup.")
	}
	folder, sep, err := backupFolder(o.Folder)
	switch {
	case err != nil:
		return "", err
	case o.CopyOnly && o.Type == engine.BackupDiff:
		return "", errors.New("A differential backup cannot be copy-only.")
	case len([]rune(o.Certificate)) > 128:
		return "", errors.New("The name of the certificate is not valid.")
	}
	var with []string
	if o.Type == engine.BackupDiff {
		with = append(with, "DIFFERENTIAL")
	}
	if o.CopyOnly {
		with = append(with, "COPY_ONLY")
	}
	switch o.Compression {
	case "": // the setting of the server
	case "on":
		with = append(with, "COMPRESSION")
	case "off":
		with = append(with, "NO_COMPRESSION")
	default:
		return "", errors.New("unknown compression")
	}
	if o.Checksum {
		with = append(with, "CHECKSUM")
	}
	if o.Certificate != "" {
		with = append(with, "ENCRYPTION (ALGORITHM = AES_256, SERVER CERTIFICATE = "+quoteName(o.Certificate)+")")
	}

	var b strings.Builder
	b.WriteString(`    -- A name for files, without the characters that Windows does not allow.
    SET @name = REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(@db,
                N'\', N'_'), N'/', N'_'), N':', N'_'), N'*', N'_'), N'?', N'_'), N'"', N'_'), N'<', N'_'), N'>', N'_'), N'|', N'_');
    IF @name <> @db
        SET @name += N'_' + CAST(DB_ID(@db) AS nvarchar(10));
`)
	if o.Subfolders {
		b.WriteString("    SET @folder = " + nstr(folder+sep) + ` + @name;
    EXEC master.sys.xp_create_subdir @folder; -- when it fails, so does BACKUP
`)
	} else {
		b.WriteString("    SET @folder = " + nstr(folder) + ";\n")
	}
	fullFirst := o.FullFirst && o.Type == engine.BackupLog && !o.CopyOnly
	if fullFirst {
		// As SQL Server sees it: NULL until a full backup starts the chain,
		// also after the recovery model was SIMPLE.
		b.WriteString(`    IF EXISTS (SELECT 1 FROM sys.database_recovery_status WHERE database_id = DB_ID(@db) AND last_log_backup_lsn IS NULL)
    BEGIN
    RAISERROR(N'%s: no full backup for the log to start from, so one is made first', 0, 1, @db) WITH NOWAIT;
`)
		b.WriteString(backupOne("DATABASE", "FULL", "bak", sep, with, o))
		b.WriteString("    END;\n    IF @error = 0\n    BEGIN\n")
	}
	what := "DATABASE"
	if o.Type == engine.BackupLog {
		what = "LOG"
	}
	b.WriteString(backupOne(what, kind, ext, sep, with, o))
	if fullFirst {
		b.WriteString("    END;\n")
	}
	return forDatabases(t.Databases, dbLoop{
		title:   "Back Up Databases",
		what:    "BACKUP " + what,
		declare: "DECLARE @name nvarchar(200), @folder nvarchar(500), @file nvarchar(1000), @size bigint;\n",
		skip:    skip,
		body:    b.String(),
	})
}

// BackupInfo implements engine.BackupInformer.
func (s *server) BackupInfo(ctx context.Context) (*engine.BackupInfo, error) {
	x := &engine.BackupInfo{Certificates: []string{}, Databases: []engine.BackupState{}}
	var folder sql.NullString
	// Before SQL Server 2019 the default folder is only in the registry.
	err := s.meta.QueryRowContext(ctx, `SET NOCOUNT ON;
DECLARE @d nvarchar(500) = CAST(SERVERPROPERTY('InstanceDefaultBackupPath') AS nvarchar(500));
IF @d IS NULL
    EXEC master.dbo.xp_instance_regread N'HKEY_LOCAL_MACHINE', N'Software\Microsoft\MSSQLServer\MSSQLServer', N'BackupDirectory', @d OUTPUT, 'no_output';
SELECT @d, CAST(COALESCE((SELECT CAST(value_in_use AS int) FROM sys.configurations WHERE name = 'backup compression default'), 0) AS bit)`).Scan(&folder, &x.Compression)
	if err != nil {
		return nil, serverError(err)
	}
	x.Folder = folder.String
	err = s.each(ctx, "", `SELECT name FROM master.sys.certificates WHERE pvt_key_encryption_type = 'MK' AND name NOT LIKE '##%' ORDER BY name`, nil, func(scan func(...any) error) error {
		var n string
		err := scan(&n)
		x.Certificates = append(x.Certificates, n)
		return err
	})
	if err != nil {
		return nil, err
	}
	return x, s.each(ctx, "", namesPrefix+backupInfo, nil, func(scan func(...any) error) error {
		var d engine.BackupState
		err := scan(&d.Name, &d.Recovery, &d.Full, &d.Diff, &d.Log)
		x.Databases = append(x.Databases, d)
		return err
	})
}
