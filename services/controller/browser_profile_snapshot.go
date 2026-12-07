package main

import (
	"archive/tar"
	"bytes"
	"io"
	"path"
	"strings"
)

// Decode a bounded profile snapshot before any filesystem mutation.
// Only ordinary directories and files within the Chrome profile are
// supported. Links, special files, duplicate names and ambiguous paths
// are rejected. The caller must clear returned file contents after use.
type browserSnapshotFile struct {
	name string
	data []byte
	dir  bool
}

func decodeBrowserSnapshot(raw []byte) ([]browserSnapshotFile, error) {
	if len(raw) == 0 || len(raw) > browserProfileCipherLimit {
		return nil, errBrowserNode
	}
	reader := tar.NewReader(bytes.NewReader(raw))
	seen := make(map[string]bool)
	var files []browserSnapshotFile
	ok := false
	defer func() {
		if !ok {
			clearBrowserSnapshot(files)
		}
	}()
	for {
		h, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil || len(files) >= 4096 {
			return nil, errBrowserNode
		}
		name := h.Name
		if h.Typeflag == tar.TypeDir {
			name = strings.TrimSuffix(name, "/")
		}
		if name == "" || len(name) > 1024 || path.Clean(name) != name ||
			strings.HasPrefix(name, "/") || name == "." || name == ".." ||
			strings.HasPrefix(name, "../") || strings.ContainsAny(name, "\\\x00") ||
			h.Linkname != "" || h.Size < 0 || h.Size > browserProfileCipherLimit {
			return nil, errBrowserNode
		}
		if _, exists := seen[name]; exists {
			return nil, errBrowserNode
		}
		if parent := path.Dir(name); parent != "." && !seen[parent] {
			return nil, errBrowserNode
		}
		item := browserSnapshotFile{name: name}
		switch h.Typeflag {
		case tar.TypeDir:
			if h.Size != 0 {
				return nil, errBrowserNode
			}
			item.dir = true
		case tar.TypeReg:
			item.data, err = io.ReadAll(io.LimitReader(reader, h.Size+1))
			if err != nil || int64(len(item.data)) != h.Size {
				clear(item.data)
				return nil, errBrowserNode
			}
		default:
			return nil, errBrowserNode
		}
		seen[name] = item.dir
		files = append(files, item)
	}
	if len(files) == 0 {
		return nil, errBrowserNode
	}
	ok = true
	return files, nil
}

func clearBrowserSnapshot(files []browserSnapshotFile) {
	for _, item := range files {
		clear(item.data)
	}
}
