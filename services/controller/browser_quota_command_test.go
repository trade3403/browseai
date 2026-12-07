package main

import (
	"context"
	"strings"
	"testing"
)

func TestBrowserQuotaCommandRejectsInvalidInput(t *testing.T) {
	const tenant = "00000000-0000-4000-8000-000000008300"
	const operation = "00000000-0000-4000-8000-000000008350"
	for _, args := range [][]string{
		nil,
		{"set", tenant, "-1", operation},
		{"set", tenant, "257", operation},
		{"set", tenant, "01", operation},
		{"set", tenant, "+1", operation},
		{"set", "invalid", "1", operation},
		{"set", tenant, "1", "invalid"},
		{"get", tenant, "1", operation},
	} {
		if browserQuotaCommand(context.Background(), nil, args, strings.NewReader("APPROVE "+strings.Join(args, " "))) == nil {
			t.Fatal("invalid command accepted")
		}
	}
	args := []string{"set", tenant, "1", operation}
	for _, input := range []string{"", "APPROVE wrong", strings.Repeat("x", 1026)} {
		if browserQuotaCommand(context.Background(), nil, args, strings.NewReader(input)) == nil {
			t.Fatal("invalid approval accepted")
		}
	}
	if browserQuotaCommand(context.Background(), nil, args, strings.NewReader("APPROVE "+strings.Join(args, " "))) == nil {
		t.Fatal("missing database accepted")
	}
}
