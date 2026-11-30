package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"io"
)

const browserProfileCipherLimit = 16 * 1024 * 1024

// Encrypt one bounded opaque record. This is not a filesystem encryption
// scheme. The caller must supply an independently protected 256-bit key.
func browserProfileAEAD(key []byte, grant browserProfileGrant) (cipher.AEAD, []byte, error) {
	if len(key) != 32 || !validBrowserProfileGrant(grant) {
		return nil, nil, errBrowserNode
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, errBrowserNode
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, errBrowserNode
	}
	aad := []byte("browseai-profile-record-v1\x00" + grant.Tenant + "\x00" + grant.Profile)
	return aead, aad, nil
}

func sealBrowserProfileRecord(key []byte, grant browserProfileGrant, plain []byte) ([]byte, error) {
	if len(plain) > browserProfileCipherLimit {
		return nil, errBrowserNode
	}
	aead, aad, err := browserProfileAEAD(key, grant)
	if err != nil {
		return nil, errBrowserNode
	}
	out := make([]byte, 1+aead.NonceSize())
	out[0] = 1
	if _, err := io.ReadFull(rand.Reader, out[1:]); err != nil {
		return nil, errBrowserNode
	}
	return aead.Seal(out, out[1:], plain, aad), nil
}

func openBrowserProfileRecord(key []byte, grant browserProfileGrant, record []byte) ([]byte, error) {
	aead, aad, err := browserProfileAEAD(key, grant)
	if err != nil {
		return nil, errBrowserNode
	}
	header := 1 + aead.NonceSize()
	if len(record) < header+aead.Overhead() || len(record) > header+aead.Overhead()+browserProfileCipherLimit || record[0] != 1 {
		return nil, errBrowserNode
	}
	plain, err := aead.Open(nil, record[1:header], record[header:], aad)
	if err != nil {
		return nil, errBrowserNode
	}
	return plain, nil
}
