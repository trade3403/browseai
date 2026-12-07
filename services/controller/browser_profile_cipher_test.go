package main

import (
	"bytes"
	"crypto/rand"
	"testing"
)

func TestBrowserProfileRecordEncryption(t *testing.T) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	grant := browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008712", Profile: "00000000-0000-4000-8000-000000008713"}
	plain := []byte("synthetic opaque fixture")
	first, err := sealBrowserProfileRecord(key, grant, plain)
	if err != nil {
		t.Fatal(err)
	}
	second, err := sealBrowserProfileRecord(key, grant, plain)
	if err != nil || bytes.Equal(first, second) {
		t.Fatal("nonce reuse or encryption failure")
	}
	got, err := openBrowserProfileRecord(key, grant, first)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatal("record round trip failed")
	}
	wrong := append([]byte(nil), key...)
	wrong[0] ^= 1
	foreign := browserProfileGrant{Tenant: grant.Profile, Profile: grant.Tenant}
	reject := func(k []byte, g browserProfileGrant, record []byte) {
		t.Helper()
		if out, err := openBrowserProfileRecord(k, g, record); err == nil || out != nil {
			t.Fatal("invalid record accepted")
		}
	}
	reject(wrong, grant, first)
	reject(key, foreign, first)
	reject(key, browserProfileGrant{}, first)
	reject(key[:16], grant, first)
	for i := range first {
		changed := append([]byte(nil), first...)
		changed[i] ^= 1
		reject(key, grant, changed)
	}
	for i := 0; i < len(first); i++ {
		reject(key, grant, first[:i])
	}
	if _, err := sealBrowserProfileRecord(key, grant, make([]byte, browserProfileCipherLimit+1)); err == nil {
		t.Fatal("oversized input accepted")
	}
	if _, err := sealBrowserProfileRecord(key[:16], grant, plain); err == nil {
		t.Fatal("short key accepted")
	}
	empty, err := sealBrowserProfileRecord(key, grant, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err = openBrowserProfileRecord(key, grant, empty)
	if err != nil || len(got) != 0 {
		t.Fatal("empty record round trip failed")
	}
}
