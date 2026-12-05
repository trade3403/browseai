package main

import "golang.org/x/sys/unix"

// Reject extended and default POSIX ACLs rather than attempting to
// interpret named identities or inherited permissions. Unexpected xattr
// errors fail closed. An unsupported ACL facility cannot supply an ACL.
func browserRuntimeNoACL(fd int) bool {
	for _, name := range []string{"system.posix_acl_access", "system.posix_acl_default"} {
		_, err := unix.Fgetxattr(fd, name, nil)
		if err != unix.ENODATA && err != unix.EOPNOTSUPP {
			return false
		}
	}
	return true
}
