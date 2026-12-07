//go:build !linux

package main

import "os"

// Credential provisioning is Linux-only until platform ACLs are validated.
func openBrowserCredentialFile(_ string) (*os.File, error) {
	return nil, errBrowserNode
}
