package main

import "bytes"

// Re-encrypt a single authenticated opaque record for a different key.
// Persisting the result and retiring the old key require a separate
// transactional migration; this function does not change any files.
func rotateBrowserProfileRecord(oldKey, newKey []byte, grant browserProfileGrant, record []byte) ([]byte, error) {
	if len(oldKey) != 32 || len(newKey) != 32 || bytes.Equal(oldKey, newKey) {
		return nil, errBrowserNode
	}
	plain, err := openBrowserProfileRecord(oldKey, grant, record)
	if err != nil {
		return nil, errBrowserNode
	}
	defer clear(plain)
	return sealBrowserProfileRecord(newKey, grant, plain)
}
