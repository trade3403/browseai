package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"io"
	"math"
	"os"

	"golang.org/x/sys/unix"
)

// Journal metadata only: no plaintext profile, credentials or encryption key.
// A separately provisioned journal authentication key is required.
type browserRecordIntent struct {
	Previous  browserProfileRecordRef
	Candidate browserProfileRecordRef
}

func validBrowserRecordIntent(v browserRecordIntent) bool {
	p, c := v.Previous, v.Candidate
	if !validBrowserProfileGrant(p.Grant) || p.Grant != c.Grant ||
		p.Generation >= math.MaxInt64 || c.Generation != p.Generation+1 ||
		!validBrowserRecordID(c.ID) || c.Digest == ([32]byte{}) {
		return false
	}
	if p.Generation == 0 {
		return p.ID == "" && p.Digest == ([32]byte{})
	}
	return validBrowserRecordID(p.ID) && p.Digest != ([32]byte{}) &&
		p.ID != c.ID && p.Digest != c.Digest
}

func browserRecordIntentMAC(key, body []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("browseai-record-intent-v1\x00"))
	m.Write(body)
	return m.Sum(nil)
}

// Persist before the first publication attempt. Keep the immutable intent
// after ambiguous results; no automatic cleanup or retry is performed.
func saveBrowserRecordIntent(root string, key []byte, v browserRecordIntent) error {
	if len(key) != 32 || !validBrowserRecordIntent(v) {
		return errBrowserNode
	}
	body, err := json.Marshal(v)
	if err != nil {
		return errBrowserNode
	}
	data := append(browserRecordIntentMAC(key, body), body...)
	fd, err := openPrivateProfileRoot(root)
	if err != nil {
		return errBrowserNode
	}
	defer unix.Close(fd)
	if !browserRuntimeNoACL(fd) {
		return errBrowserNode
	}
	name := "intent-" + v.Candidate.ID
	tmp := ".pending-" + name
	child, err := unix.Openat(fd, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return errBrowserNode
	}
	defer unix.Unlinkat(fd, tmp, 0)
	f := os.NewFile(uintptr(child), "record-intent")
	if f.Chmod(0600) != nil || !browserRuntimeNoACL(child) {
		f.Close()
		return errBrowserNode
	}
	n, writeErr := f.Write(data)
	syncErr := f.Sync()
	closeErr := f.Close()
	if n != len(data) || writeErr != nil || syncErr != nil || closeErr != nil {
		return errBrowserNode
	}
	if unix.Renameat2(fd, tmp, fd, name, unix.RENAME_NOREPLACE) != nil || unix.Fsync(fd) != nil {
		return errBrowserNode
	}
	return nil
}

func loadBrowserRecordIntent(root, id string, key []byte) (browserRecordIntent, error) {
	var v browserRecordIntent
	if len(key) != 32 || !validBrowserRecordID(id) {
		return v, errBrowserNode
	}
	fd, err := openPrivateProfileRoot(root)
	if err != nil {
		return v, errBrowserNode
	}
	defer unix.Close(fd)
	if !browserRuntimeNoACL(fd) {
		return v, errBrowserNode
	}
	child, err := unix.Openat(fd, "intent-"+id, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return v, errBrowserNode
	}
	f := os.NewFile(uintptr(child), "record-intent")
	defer f.Close()
	var st, after unix.Stat_t
	const limit = 4096
	if unix.Fstat(child, &st) != nil || st.Uid != uint32(os.Geteuid()) ||
		st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&07777 != 0600 ||
		st.Nlink != 1 || st.Size <= sha256.Size || st.Size > limit || !browserRuntimeNoACL(child) {
		return v, errBrowserNode
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) != st.Size || unix.Fstat(child, &after) != nil ||
		after.Size != st.Size || after.Mode != st.Mode || after.Uid != st.Uid ||
		after.Nlink != st.Nlink || after.Mtim != st.Mtim || after.Ctim != st.Ctim {
		return v, errBrowserNode
	}
	body := data[sha256.Size:]
	if !hmac.Equal(data[:sha256.Size], browserRecordIntentMAC(key, body)) || json.Unmarshal(body, &v) != nil {
		return browserRecordIntent{}, errBrowserNode
	}
	canonical, err := json.Marshal(v)
	if err != nil || !bytes.Equal(canonical, body) || !validBrowserRecordIntent(v) || v.Candidate.ID != id {
		return browserRecordIntent{}, errBrowserNode
	}
	return v, nil
}

// Recover by explicit intent ID using fresh live authorization. The journal
// is never itself a trusted head, and does not authorize publication.
func recoverBrowserRecordIntent(ctx context.Context, reader *sql.DB, journalRoot, recordRoot, id string, journalKey, recordKey []byte, in browserProfileRequest, token string) (browserRecordResolution, error) {
	v, err := loadBrowserRecordIntent(journalRoot, id, journalKey)
	if err != nil {
		return browserRecordUnknown, errBrowserNode
	}
	return reconcileBrowserRecord(ctx, reader, recordRoot, recordKey, in, token, v.Previous, v.Candidate)
}
