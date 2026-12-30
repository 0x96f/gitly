// Package limit caps how many things may run at once, in total and per key.
package limit

import (
	"errors"
	"net/netip"
	"strings"
	"sync"
)

var (
	// ErrTotal means the cap shared by all keys is reached.
	ErrTotal = errors.New("total concurrency limit reached")
	// ErrKey means the cap of this one key is reached.
	ErrKey = errors.New("per-key concurrency limit reached")
)

// Limiter counts the slots in use, in total and per key. It is safe for
// concurrent use.
type Limiter struct {
	total  int
	perKey int

	mu    sync.Mutex
	inUse int
	keys  map[string]int
}

// New returns a Limiter that hands out at most perKey slots to one key, and
// at most total slots to all keys together. A total of 0 means no total cap.
func New(total, perKey int) *Limiter {
	return &Limiter{total: total, perKey: perKey, keys: make(map[string]int)}
}

// Acquire takes a slot for key. It never waits: when no slot is free it
// returns ErrKey or ErrTotal and a nil release. The caller must call release
// when done. Calling release again does nothing.
func (l *Limiter) Acquire(key string) (release func(), err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.keys[key] >= l.perKey {
		return nil, ErrKey
	}
	if l.total > 0 && l.inUse >= l.total {
		return nil, ErrTotal
	}
	l.inUse++
	l.keys[key]++

	var once sync.Once
	return func() { once.Do(func() { l.release(key) }) }, nil
}

func (l *Limiter) release(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.inUse--
	l.keys[key]--
	// Drop idle keys, so the map only holds keys in use.
	if l.keys[key] <= 0 {
		delete(l.keys, key)
	}
}

// IPKey turns an address, with or without a port, into a limiter key. IPv6
// addresses in the same /64 share a key, because one client usually controls
// a whole /64. An IPv4-mapped IPv6 address gets the key of its IPv4 address.
// Input that is not an address is returned unchanged.
func IPKey(addr string) string {
	s := strings.TrimSpace(addr)
	ip, err := netip.ParseAddr(s)
	if err != nil {
		ap, err := netip.ParseAddrPort(s)
		if err != nil {
			return addr
		}
		ip = ap.Addr()
	}
	ip = ip.Unmap().WithZone("")
	if ip.Is4() {
		return ip.String()
	}
	prefix, err := ip.Prefix(64)
	if err != nil {
		return addr
	}
	return prefix.String()
}
