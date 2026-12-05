package main

import (
	"context"
	"testing"
	"time"
)

func TestBrowserRuntimeClaimMonitor(t *testing.T) {
	token, err := newBrowserCredential()
	if err != nil {
		t.Fatal(err)
	}
	in := browserProfileRequest{ID: "00000000-0000-4000-8000-000000008710", Generation: 1, Reservation: "00000000-0000-4000-8000-000000008711", Fence: 2}
	grant := browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008712", Profile: "00000000-0000-4000-8000-000000008713"}
	for _, mode := range []string{"revoked", "changed", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			calls := 0
			check := func(ctx context.Context, got browserProfileRequest, credential string) (browserProfileGrant, error) {
				calls++
				if got != in || credential != token {
					t.Fatal("claim binding changed")
				}
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("missing deadline")
				}
				if calls == 2 {
					switch mode {
					case "revoked":
						return browserProfileGrant{}, errBrowserNode
					case "changed":
						return browserProfileGrant{Tenant: grant.Profile, Profile: grant.Tenant}, nil
					case "cancelled":
						cancel()
					}
				}
				return grant, nil
			}
			if monitorBrowserRuntimeClaim(ctx, in, token, grant, check, time.Millisecond) == nil || calls != 2 {
				t.Fatalf("monitor failed closed incorrectly: calls=%d", calls)
			}
		})
	}
	calls := 0
	check := func(context.Context, browserProfileRequest, string) (browserProfileGrant, error) {
		calls++
		return grant, nil
	}
	if monitorBrowserRuntimeClaim(context.Background(), in, token, grant, check, 0) == nil ||
		monitorBrowserRuntimeClaim(context.Background(), in, token, grant, check, 6*time.Second) == nil ||
		monitorBrowserRuntimeClaim(context.Background(), in, "", grant, check, time.Second) == nil {
		t.Fatal("invalid monitor accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if monitorBrowserRuntimeClaim(ctx, in, token, grant, check, time.Second) == nil || calls != 0 {
		t.Fatal("cancelled or invalid monitor contacted checker")
	}
}

func TestBrowserRuntimeCheckDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	release := make(chan struct{})
	defer close(release)
	check := func(context.Context, browserProfileRequest, string) (browserProfileGrant, error) {
		<-release
		return browserProfileGrant{}, nil
	}
	start := time.Now()
	if boundedBrowserRuntimeCheck(ctx, browserProfileRequest{}, "", browserProfileGrant{}, check) {
		t.Fatal("noncooperative check passed after deadline")
	}
	if time.Since(start) > time.Second {
		t.Fatal("checker blocked the deadline")
	}
}
