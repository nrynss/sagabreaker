package store

import (
	"testing"
)

// TestEmailCodeLifecycleStore: hashed codes verify exactly once,
// mismatches cost attempts, expiry deletes, and a resend replaces.
func TestEmailCodeLifecycleStore(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	now := int64(1_700_000_000)
	const key = "pending1"
	// The store compares hash strings opaquely; the binding to the
	// flow cookie lives in httpapi.codeHash.
	hash := func(code string) string { return "h-" + code }
	if err := s.PutEmailCode(ctx, key, "em-a", hash("111111"), now+600, now); err != nil {
		t.Fatal(err)
	}
	// Four wrong guesses cost four attempts but do not burn it yet.
	for i := 0; i < 4; i++ {
		if ok, err := s.CheckEmailCode(ctx, key, "em-a", hash("999999"), now+1, 5); err != nil || ok {
			t.Fatalf("wrong %d: ok=%v err=%v", i, ok, err)
		}
	}
	if ok, err := s.CheckEmailCode(ctx, key, "em-a", hash("111111"), now+2, 5); err != nil || !ok {
		t.Fatalf("correct: ok=%v err=%v", ok, err)
	}
	// Single use: the same code never verifies twice.
	if ok, err := s.CheckEmailCode(ctx, key, "em-a", hash("111111"), now+3, 5); err != nil || ok {
		t.Fatalf("replay: ok=%v err=%v", ok, err)
	}
	// The fifth wrong guess burns.
	if err := s.PutEmailCode(ctx, key, "em-a", hash("222222"), now+600, now); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if ok, err := s.CheckEmailCode(ctx, key, "em-a", hash("999999"), now+1, 5); err != nil || ok {
			t.Fatalf("burn %d: ok=%v err=%v", i, ok, err)
		}
	}
	if ok, err := s.CheckEmailCode(ctx, key, "em-a", hash("222222"), now+1, 5); err != nil || ok {
		t.Fatalf("burned code verified: ok=%v err=%v", ok, err)
	}
	// Expiry refuses and deletes.
	if err := s.PutEmailCode(ctx, key, "em-a", hash("333333"), now+10, now); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.CheckEmailCode(ctx, key, "em-a", hash("333333"), now+10, 5); err != nil || ok {
		t.Fatalf("at-expiry: ok=%v err=%v", ok, err)
	}
	// A wrong account for the flow costs an attempt like a wrong code.
	if err := s.PutEmailCode(ctx, key, "em-a", hash("444444"), now+600, now); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.CheckEmailCode(ctx, key, "em-b", hash("444444"), now+1, 5); err != nil || ok {
		t.Fatalf("wrong account: ok=%v err=%v", ok, err)
	}
	if ok, err := s.CheckEmailCode(ctx, key, "em-a", hash("444444"), now+1, 5); err != nil || !ok {
		t.Fatalf("right account after one burn: ok=%v err=%v", ok, err)
	}
	// Opportunistic sweeps (start / sign-in call these): expired
	// codes and sessions are deleted in bulk.
	if err := s.PutEmailCode(ctx, "stale", "em-a", hash("555555"), now+10, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SweepExpiredEmailCodes(ctx, now+20); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.CheckEmailCode(ctx, "stale", "em-a", hash("555555"), now+21, 5); err != nil || ok {
		t.Fatalf("swept code verified: ok=%v err=%v", ok, err)
	}
}

// TestAccountSessionStore: sessions resolve, expire and revoke.
func TestAccountSessionStore(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	const now = int64(1_700_000_000)
	if _, err := s.UpsertAccount(ctx, "em-a", "A@x.dev", now); err != nil {
		t.Fatal(err)
	}
	// Display address is stored once.
	if got, err := s.UpsertAccount(ctx, "em-a", "other@x.dev", now+1); err != nil || got != "A@x.dev" {
		t.Fatalf("upsert again: got=%q err=%v", got, err)
	}
	if err := s.CreateAccountSession(ctx, "tokhash", "em-a", now, now+100); err != nil {
		t.Fatal(err)
	}
	if id, email, ok, err := s.AccountBySessionToken(ctx, "tokhash", now+50); err != nil || !ok || id != "em-a" || email != "A@x.dev" {
		t.Fatalf("resolve: %q %q %v %v", id, email, ok, err)
	}
	if _, _, ok, err := s.AccountBySessionToken(ctx, "tokhash", now+100); err != nil || ok {
		t.Fatalf("at expiry: ok=%v err=%v", ok, err)
	}
	// Expired sessions are swept on read.
	if _, _, ok, _ := s.AccountBySessionToken(ctx, "tokhash", now); ok {
		t.Fatal("expired session resurrected")
	}
	if err := s.CreateAccountSession(ctx, "tok2", "em-a", now, now+100); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAccountSession(ctx, "tok2"); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, _ := s.AccountBySessionToken(ctx, "tok2", now); ok {
		t.Fatal("deleted session resolves")
	}
}
