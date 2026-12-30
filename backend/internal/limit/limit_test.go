package limit

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func mustAcquire(t *testing.T, l *Limiter, key string) func() {
	t.Helper()
	release, err := l.Acquire(key)
	if err != nil {
		t.Fatalf("Acquire(%q): %v", key, err)
	}
	return release
}

func TestPerKeyLimit(t *testing.T) {
	l := New(0, 2)
	releaseA := mustAcquire(t, l, "a")
	mustAcquire(t, l, "a")
	if release, err := l.Acquire("a"); !errors.Is(err, ErrKey) || release != nil {
		t.Fatalf("third slot for a: err = %v, want ErrKey and no release", err)
	}
	mustAcquire(t, l, "b")

	releaseA()
	mustAcquire(t, l, "a")
}

func TestTotalLimit(t *testing.T) {
	l := New(2, 2)
	releaseA := mustAcquire(t, l, "a")
	mustAcquire(t, l, "b")
	if _, err := l.Acquire("c"); !errors.Is(err, ErrTotal) {
		t.Fatalf("slot past the total: err = %v, want ErrTotal", err)
	}
	if _, ok := l.keys["c"]; ok {
		t.Fatal("a refused key was stored")
	}
	releaseA()
	mustAcquire(t, l, "c")
}

func TestReleaseTwiceFreesOneSlot(t *testing.T) {
	l := New(0, 2)
	release := mustAcquire(t, l, "a")
	mustAcquire(t, l, "a")
	release()
	release()
	if l.inUse != 1 || l.keys["a"] != 1 {
		t.Fatalf("inUse = %d, a = %d, want 1 and 1", l.inUse, l.keys["a"])
	}
}

func TestIdleKeysAreDropped(t *testing.T) {
	l := New(0, 1)
	for _, key := range []string{"a", "b", "c"} {
		mustAcquire(t, l, key)()
	}
	if len(l.keys) != 0 || l.inUse != 0 {
		t.Fatalf("keys = %v, inUse = %d, want none", l.keys, l.inUse)
	}
}

func TestConcurrentAcquire(t *testing.T) {
	const perKey, total = 3, 5
	l := New(total, perKey)
	var running atomic.Int64
	var wg sync.WaitGroup
	for i := range 64 {
		key := string(rune('a' + i%4))
		wg.Go(func() {
			for range 200 {
				release, err := l.Acquire(key)
				if err != nil {
					continue
				}
				if n := running.Add(1); n > total {
					t.Errorf("%d slots in use, cap is %d", n, total)
				}
				running.Add(-1)
				release()
			}
		})
	}
	wg.Wait()
	if l.inUse != 0 || len(l.keys) != 0 {
		t.Fatalf("after all releases: inUse = %d, keys = %v", l.inUse, l.keys)
	}
}

func TestIPKey(t *testing.T) {
	long := strings.Repeat("1", 10_000)
	tests := []struct{ in, want string }{
		{"192.0.2.1", "192.0.2.1"},
		{"192.0.2.1:50000", "192.0.2.1"},
		{" 192.0.2.1 ", "192.0.2.1"},
		{"::ffff:192.0.2.1", "192.0.2.1"},
		{"[::ffff:192.0.2.1]:22", "192.0.2.1"},
		{"2001:db8:1:2::1", "2001:db8:1:2::/64"},
		{"[2001:db8:1:2:ffff::9]:22", "2001:db8:1:2::/64"},
		{"2001:db8:1:3::1", "2001:db8:1:3::/64"},
		{"fe80::1%eth0", "fe80::/64"},
		{"[fe80::1%eth0]:22", "fe80::/64"},
		// Not addresses: returned unchanged.
		{"", ""},
		{"unknown", "unknown"},
		{"192.0.2.1:99999", "192.0.2.1:99999"},
		{"192.0.2.999", "192.0.2.999"},
		{"192.0.2.1, 10.0.0.1", "192.0.2.1, 10.0.0.1"},
		{"192.0.2.1\x00", "192.0.2.1\x00"},
		{"/tmp/gitly.sock", "/tmp/gitly.sock"},
		{long, long},
	}
	for _, tt := range tests {
		if got := IPKey(tt.in); got != tt.want {
			t.Errorf("IPKey(%.60q) = %.60q, want %.60q", tt.in, got, tt.want)
		}
	}
}
