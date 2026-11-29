package main

import (
	"context"
	"strings"
	"testing"
)

func TestBrowserReleaseCommandRejectsInvalidInput(t *testing.T) {
	const reservation = "00000000-0000-4000-8000-000000008404"
	const node = "00000000-0000-4000-8000-000000008402"
	const operation = "00000000-0000-4000-8000-000000008406"
	digest := strings.Repeat("ab", 32)
	for _, args := range [][]string{
		nil,
		{"running", reservation, node, "1", operation, digest},
		{"unstarted", "invalid", node, "1", operation, digest},
		{"unstarted", reservation, node, "0", operation, digest},
		{"unstarted", reservation, node, "01", operation, digest},
		{"unstarted", reservation, node, "1", operation, "abcd"},
		{"unstarted", reservation, node, "1", operation, strings.ToUpper(digest)},
	} {
		if browserReleaseCommand(context.Background(), nil, args, strings.NewReader("APPROVE "+strings.Join(args, " "))) == nil {
			t.Fatal("invalid release command accepted")
		}
	}
	args := []string{"unstarted", reservation, node, "1", operation, digest}
	for _, approval := range []string{"", "APPROVE wrong", strings.Repeat("x", 1026)} {
		if browserReleaseCommand(context.Background(), nil, args, strings.NewReader(approval)) == nil {
			t.Fatal("invalid approval accepted")
		}
	}
	if browserReleaseCommand(context.Background(), nil, args, strings.NewReader("APPROVE "+strings.Join(args, " "))) == nil {
		t.Fatal("missing database accepted")
	}
}
