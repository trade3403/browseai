package main

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// The operator provisions a separate traversal-only root and tenant
// directories. Only the leaf belongs to the mapped runtime identity.
// No directory is created, repaired, or chowned by this helper.
func openBrowserRuntimeDir(root string, grant browserProfileGrant, identities *browserRuntimeMap) (*os.File, error) {
	id, err := identities.resolve(grant)
	if err != nil || !filepath.IsAbs(root) || filepath.Clean(root) != root || root == "/" {
		return nil, errBrowserNode
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errBrowserNode
	}
	defer func() { unix.Close(fd) }()
	parts := strings.Split(strings.TrimPrefix(root, "/"), "/")
	parts = append(parts, grant.Tenant, grant.Profile)
	for i, part := range parts {
		var st unix.Stat_t
		if !browserRuntimeNoACL(fd) || unix.Fstat(fd, &st) != nil || (st.Uid != 0 && st.Uid != uint32(os.Geteuid())) ||
			st.Mode&0022 != 0 || st.Mode&0001 == 0 {
			return nil, errBrowserNode
		}
		next, err := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil, errBrowserNode
		}
		if i == len(parts)-1 {
			if !browserRuntimeNoACL(next) || unix.Fstat(next, &st) != nil || st.Uid != id.UID || st.Gid != id.GID || st.Mode&07777 != 0700 {
				unix.Close(next)
				return nil, errBrowserNode
			}
			return os.NewFile(uintptr(next), "runtime-profile"), nil
		}
		unix.Close(fd)
		fd = next
		if i >= len(parts)-3 {
			if unix.Fstat(fd, &st) != nil || st.Uid != uint32(os.Geteuid()) || st.Mode&07777 != 0711 {
				return nil, errBrowserNode
			}
		}
	}
	return nil, errBrowserNode
}
