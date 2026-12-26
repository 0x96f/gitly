package auth

import (
	"sync"
	"testing"
	"time"
)

func TestRateLimiterReserveRelease(t *testing.T) {
	rl := NewRateLimiter(2, 10*time.Second)
	base := time.Unix(1_700_000_000, 0)

	// A released reservation does not count, so successes are free.
	for i := 0; i < 5; i++ {
		release, ok := rl.ReserveAt("acct", base.Add(time.Duration(i)*time.Millisecond))
		if !ok {
			t.Fatalf("reservation %d refused", i)
		}
		release()
	}

	// Kept reservations (failures) count against the limit.
	if _, ok := rl.ReserveAt("acct", base.Add(time.Second)); !ok {
		t.Fatal("first failure refused")
	}
	if _, ok := rl.ReserveAt("acct", base.Add(2*time.Second)); !ok {
		t.Fatal("second failure refused")
	}
	if _, ok := rl.ReserveAt("acct", base.Add(3*time.Second)); ok {
		t.Fatal("third attempt should be refused")
	}
	if _, ok := rl.ReserveAt("other", base.Add(3*time.Second)); !ok {
		t.Fatal("other key should not be limited")
	}
	// The window slides.
	if _, ok := rl.ReserveAt("acct", base.Add(11500*time.Millisecond)); !ok {
		t.Fatal("attempt after the window should be allowed")
	}
}

func TestRateLimiterReleaseIsIdempotent(t *testing.T) {
	rl := NewRateLimiter(2, time.Minute)
	now := time.Unix(1_700_000_000, 0)
	keep, _ := rl.ReserveAt("k", now)
	_ = keep
	release, ok := rl.ReserveAt("k", now) // same instant as the kept one
	if !ok {
		t.Fatal("second reservation refused")
	}
	release()
	release() // must not remove the kept reservation too
	if _, ok := rl.ReserveAt("k", now); !ok {
		t.Fatal("slot freed by release should be usable")
	}
	if _, ok := rl.ReserveAt("k", now); ok {
		t.Fatal("double release freed a kept reservation")
	}
}

func TestRateLimiterReserveConcurrent(t *testing.T) {
	// Hostile: parallel guesses cannot get more attempts than the limit.
	rl := NewRateLimiter(5, time.Minute)
	var wg sync.WaitGroup
	var mu sync.Mutex
	granted := 0
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok := rl.Reserve("acct"); ok {
				mu.Lock()
				granted++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if granted != 5 {
		t.Fatalf("granted %d reservations, want 5", granted)
	}
}
