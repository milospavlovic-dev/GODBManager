package mssql

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf16"

	"godbmanager/internal/engine"
)

var _ engine.FileBrowser = (*server)(nil)

// maxEntries is how much of a folder is listed.
const maxEntries = 5000

// The function also goes into subfolders, unless level is asked for. Its
// times are UTC; one that is not known is in 1601. Its full path is cut at
// 256 characters, so it is not used.
const listFolder = `SELECT TOP (@p2) file_or_directory_name, CAST(is_directory AS bit), COALESCE(size_in_bytes, 0),
       CASE WHEN last_write_time < '19800101' THEN '' ELSE CONVERT(varchar(19), DATEADD(minute, DATEPART(tzoffset, SYSDATETIMEOFFSET()), last_write_time), 120) END
  FROM sys.dm_os_enumerate_filesystem(@p1, N'*')
 WHERE level = 0 AND NOT (is_system = 1 AND is_hidden = 1)
 ORDER BY is_directory DESC, CASE WHEN is_directory = 1 THEN file_or_directory_name END, last_write_time DESC, file_or_directory_name`

// ListFolder implements engine.FileBrowser.
func (s *server) ListFolder(ctx context.Context, path string, start bool) (*engine.Folder, error) {
	x := &engine.Folder{Drives: []string{}, Entries: []engine.FileOnDisk{}}
	path = cleanPath(path)
	found := false
	if path != "" {
		var err error
		if path, found, err = s.folderOf(ctx, path); err != nil {
			return nil, err
		}
	}
	if !found && start {
		info, err := s.BackupInfo(ctx)
		if err != nil {
			return nil, err
		}
		if path = cleanPath(info.Folder); path != "" {
			if path, found, err = s.folderOf(ctx, path); err != nil {
				return nil, err
			}
		}
	}
	if !found {
		return nil, fmt.Errorf("The server has no folder %s, or the account of SQL Server may not open it.", path)
	}
	x.Path, x.Parent = path, parentPath(path)
	err := s.each(ctx, "", `SELECT fixed_drive_path FROM sys.dm_os_enumerate_fixed_drives ORDER BY fixed_drive_path`, nil, func(scan func(...any) error) error {
		var d string
		err := scan(&d)
		x.Drives = append(x.Drives, cleanPath(d))
		return err
	})
	if err != nil {
		return nil, err
	}
	err = s.each(ctx, "", listFolder, []any{joinPath(path, ""), maxEntries + 1}, func(scan func(...any) error) error {
		var f engine.FileOnDisk
		err := scan(&f.Name, &f.Folder, &f.Size, &f.Time)
		f.Path = joinPath(path, f.Name)
		x.Entries = append(x.Entries, f)
		return err
	})
	if len(x.Entries) > maxEntries {
		x.Entries, x.Cut = x.Entries[:maxEntries], true
	}
	return x, err
}

// folderOf is the path when it is a folder, or the folder of a file.
func (s *server) folderOf(ctx context.Context, path string) (string, bool, error) {
	if len(utf16.Encode([]rune(path))) > 254 { // the parameter is nvarchar(255), and a separator is added
		return path, false, nil
	}
	var file, folder bool
	err := s.meta.QueryRowContext(ctx, `SELECT CAST(file_exists AS bit), CAST(file_is_a_directory AS bit) FROM sys.dm_os_file_exists(@p1)`, path).Scan(&file, &folder)
	if err != nil {
		return path, false, serverError(err)
	}
	if file && !folder {
		if p := parentPath(path); p != "" {
			return p, true, nil
		}
	}
	return path, folder, nil
}

// separator is that of the system a path is of: only Linux paths start with /.
func separator(path string) string {
	if strings.HasPrefix(path, "/") {
		return "/"
	}
	return `\`
}

// cleanPath takes away what is typed around a path, and the separator at its
// end, except where it is the top: / and C:\.
func cleanPath(path string) string {
	path = strings.Trim(strings.TrimSpace(path), `"`)
	if path == "" {
		return ""
	}
	sep := separator(path)
	if sep == `\` {
		path = strings.ReplaceAll(path, "/", `\`)
	}
	path = strings.TrimRight(path, sep)
	if path == "" || len(path) == 2 && path[1] == ':' {
		return path + sep
	}
	return path
}

func joinPath(folder, name string) string {
	return strings.TrimRight(folder, separator(folder)) + separator(folder) + name
}

// parentPath is empty for / and C:\, and for \\server\share.
func parentPath(path string) string {
	sep := separator(path)
	i := strings.LastIndex(path, sep)
	if i < 0 || path == cleanPath(path[:i+1]) {
		return ""
	}
	if strings.HasPrefix(path, `\\`) && strings.Count(path, sep) <= 3 {
		return ""
	}
	return cleanPath(path[:i+1])
}
