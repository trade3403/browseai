package main

import "math"

// The current reference must come from a trusted, independently durable
// authority. A reference stored beside the ciphertext is not rollback proof.
type browserProfileRecordRef struct {
	Grant      browserProfileGrant
	Generation uint64
	ID         string
	Digest     [32]byte
}

func stageBrowserProfileVersion(root string, key []byte, grant browserProfileGrant, previous uint64, plain []byte) (browserProfileRecordRef, error) {
	if previous == math.MaxUint64 {
		return browserProfileRecordRef{}, errBrowserNode
	}
	id, digest, err := persistBrowserProfileRecordDigest(root, key, grant, plain)
	if err != nil {
		return browserProfileRecordRef{}, errBrowserNode
	}
	return browserProfileRecordRef{Grant: grant, Generation: previous + 1, ID: id, Digest: digest}, nil
}

// Accept only the externally selected exact reference, not merely any
// authentic ciphertext for the same profile.
func openBrowserProfileVersion(root string, key []byte, grant browserProfileGrant, generation uint64, ref browserProfileRecordRef) ([]byte, error) {
	if generation == 0 || ref.Generation != generation || ref.Grant != grant || ref.Digest == ([32]byte{}) {
		return nil, errBrowserNode
	}
	return readPersistedBrowserProfileRecordDigest(root, ref.ID, key, grant, &ref.Digest)
}
