package main

import (
	"context"
	"testing"
)

func TestPrepareRestoredBrowserRuntimeRequiresAuthority(t *testing.T) {
	runtime, head, err := prepareRestoredBrowserRuntime(context.Background(), nil, "", "", "", "", nil, nil, browserProfileRequest{}, "", 8, nil)
	if err == nil || runtime != nil || head != (browserProfileRecordRef{}) {
		t.Fatal("missing authority admitted")
	}
}

func TestRestoreVerifiedBrowserHeadRejectsStaleAuthority(t *testing.T) {
	_, target, _, _, _ := browserViewFixture(t)
	head := browserProfileRecordRef{Grant: target.Grant, Generation: 1}
	if restoreVerifiedBrowserHead(context.Background(), nil, nil, "", nil, head, nil) == nil {
		t.Fatal("missing runtime admitted")
	}
}
