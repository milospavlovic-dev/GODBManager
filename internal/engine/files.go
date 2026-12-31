package engine

import "context"

// ---- Files on the server (ADR-0020) ----

// Folder is a folder on the machine of the server.
type Folder struct {
	Path    string       `json:"path"`
	Parent  string       `json:"parent,omitempty"` // empty at the top
	Drives  []string     `json:"drives"`
	Entries []FileOnDisk `json:"entries"`       // folders by name, then files, the newest first
	Cut     bool         `json:"cut,omitempty"` // there are more
}

// FileOnDisk is a file or a folder in a Folder.
type FileOnDisk struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Folder bool   `json:"folder,omitempty"`
	Size   int64  `json:"size"`
	Time   string `json:"time,omitempty"` // last written, YYYY-MM-DD HH:MM:SS of the server
}

// FileBrowser looks at the disks of the server.
type FileBrowser interface {
	// ListFolder lists a folder, or the one a file is in. With start a path
	// that is empty or not there gives the backup folder instead of an error.
	ListFolder(ctx context.Context, path string, start bool) (*Folder, error)
}
