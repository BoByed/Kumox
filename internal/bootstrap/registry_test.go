package bootstrap

import (
	"testing"
	"time"
)

func TestRegistryVerifySecret(t *testing.T) {
	reg := NewRegistry("super-secret", 5*time.Minute)

	if !reg.VerifySecret("super-secret") {
		t.Fatal("expected matching secret to pass verification")
	}
	if reg.VerifySecret("wrong-secret") {
		t.Fatal("expected mismatched secret to fail verification")
	}
	if reg.VerifySecret("") {
		t.Fatal("expected empty secret to fail verification")
	}

	emptyReg := NewRegistry("", 5*time.Minute)
	if emptyReg.VerifySecret("") {
		t.Fatal("expected registry with empty configured secret to reject all requests")
	}
}

func TestRegistryOneTimeConsumeAndTTL(t *testing.T) {
	current := time.Date(2026, 11, 30, 19, 0, 0, 0, time.UTC)
	reg := NewRegistry("secret", 2*time.Minute)
	reg.now = func() time.Time { return current }

	reg.RegisterPending("k8s-worker-203", 203, "pve-1")
	if got := len(reg.ListPending()); got != 1 {
		t.Fatalf("expected 1 pending entry, got %d", got)
	}

	entry, ok := reg.ConsumePending("k8s-worker-203")
	if !ok {
		t.Fatal("expected first consume to succeed")
	}
	if entry.VMID != 203 || entry.Host != "pve-1" {
		t.Fatalf("unexpected entry: %+v", entry)
	}

	if _, ok := reg.ConsumePending("k8s-worker-203"); ok {
		t.Fatal("expected second consume to fail (one-time use)")
	}

	// Register another and advance past TTL
	reg.RegisterPending("k8s-worker-204", 204, "pve-2")
	current = current.Add(3 * time.Minute)

	if _, ok := reg.ConsumePending("k8s-worker-204"); ok {
		t.Fatal("expected expired entry to be rejected")
	}
	if got := len(reg.ListPending()); got != 0 {
		t.Fatalf("expected 0 pending entries after expiration, got %d", got)
	}
}
