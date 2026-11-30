package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// Store a bounded opaque record in an operator-only directory. Publish an
// immutable ciphertext using a no-replace rename. A trusted external
// generation pointer is still required for rollback protection.
func persistBrowserProfileRecord(root string, key []byte, grant browserProfileGrant, plain []byte) (string, error) {
	id, _, err := persistBrowserProfileRecordDigest(root, key, grant, plain)
	return id, err
}

func persistBrowserProfileRecordDigest(root string, key []byte, grant browserProfileGrant, plain []byte) (string, [32]byte, error) {
	record, err := sealBrowserProfileRecord(key, grant, plain)
	if err != nil {
		return "", [32]byte{}, errBrowserNode
	}
	fd, err := openPrivateProfileRoot(root)
	if err != nil {
		return "", [32]byte{}, errBrowserNode
	}
	defer unix.Close(fd)
	if !browserRuntimeNoACL(fd) {
		return "", [32]byte{}, errBrowserNode
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", [32]byte{}, errBrowserNode
	}
	id := hex.EncodeToString(random[:])
	tmp, name := ".pending-"+id, "record-"+id
	child, err := unix.Openat(fd, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return "", [32]byte{}, errBrowserNode
	}
	defer unix.Unlinkat(fd, tmp, 0)
	f := os.NewFile(uintptr(child), "pending-record")
	if f.Chmod(0600) != nil || !browserRuntimeNoACL(child) {
		f.Close()
		return "", [32]byte{}, errBrowserNode
	}
	n, writeErr := f.Write(record)
	syncErr := f.Sync()
	closeErr := f.Close()
	if n != len(record) || writeErr != nil || syncErr != nil || closeErr != nil {
		return "", [32]byte{}, errBrowserNode
	}
	if unix.Renameat2(fd, tmp, fd, name, unix.RENAME_NOREPLACE) != nil {
		return "", [32]byte{}, errBrowserNode
	}
	if unix.Fsync(fd) != nil {
		// Publication may have succeeded; do not delete the immutable file.
		return "", [32]byte{}, errBrowserNode
	}
	return id, sha256.Sum256(record), nil
}

func readPersistedBrowserProfileRecord(root, id string, key []byte, grant browserProfileGrant) ([]byte, error) {
	return readPersistedBrowserProfileRecordDigest(root, id, key, grant, nil)
}

func readPersistedBrowserProfileRecordDigest(root, id string, key []byte, grant browserProfileGrant, expected *[32]byte) ([]byte, error) {
	rawID, err := hex.DecodeString(id)
	if err != nil || len(rawID) != 16 || hex.EncodeToString(rawID) != id {
		return nil, errBrowserNode
	}
	fd, err := openPrivateProfileRoot(root)
	if err != nil {
		return nil, errBrowserNode
	}
	defer unix.Close(fd)
	if !browserRuntimeNoACL(fd) {
		return nil, errBrowserNode
	}
	child, err := unix.Openat(fd, "record-"+id, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errBrowserNode
	}
	f := os.NewFile(uintptr(child), "profile-record")
	defer f.Close()
	var st unix.Stat_t
	const limit = browserProfileCipherLimit + 29
	if unix.Fstat(child, &st) != nil || st.Uid != uint32(os.Geteuid()) ||
		st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&07777 != 0600 ||
		st.Nlink != 1 || st.Size < 29 || st.Size > limit || !browserRuntimeNoACL(child) {
		return nil, errBrowserNode
	}
	record, err := io.ReadAll(io.LimitReader(f, limit+1))
	var after unix.Stat_t
	if err != nil || int64(len(record)) != st.Size || unix.Fstat(child, &after) != nil ||
		after.Size != st.Size || after.Mode != st.Mode || after.Uid != st.Uid ||
		after.Nlink != st.Nlink || after.Mtim != st.Mtim || after.Ctim != st.Ctim {
		return nil, errBrowserNode
	}
	if expected != nil {
		actual := sha256.Sum256(record)
		if subtle.ConstantTimeCompare(actual[:], expected[:]) != 1 {
			return nil, errBrowserNode
		}
	}
	return openBrowserProfileRecord(key, grant, record)
}
