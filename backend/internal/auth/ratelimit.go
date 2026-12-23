package auth

import (
	"sync"
	"time"
)

// RateLimiter is a thread-safe in-memory sliding-window rate limiter keyed by arbitrary strings.
type RateLimiter struct {
	mu          sync.Mutex
	limit       int
	window      time.Duration
	entries     map[string][]time.Time
	lastCleanup time.Time
}

// NewRateLimiter creates a sliding-window rate limiter allowing up to limit events per window.
func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	if limit <= 0 {
		limit = 1
	}
	if window <= 0 {
		window = time.Minute
	}
	return &RateLimiter{
		limit:       limit,
		window:      window,
		entries:     make(map[string][]time.Time),
		lastCleanup: time.Now(),
	}
}

// Allow reports whether an event for key is allowed at the current time.
func (rl *RateLimiter) Allow(key string) bool {
	return rl.AllowAt(key, time.Now())
}

// AllowAt reports whether an event for key is allowed at time now.
func (rl *RateLimiter) AllowAt(key string, now time.Time) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	cutoff := now.Add(-rl.window)

	// Periodic sweep to evict idle keys.
	if now.Sub(rl.lastCleanup) >= rl.window {
		for k, times := range rl.entries {
			pruned := pruneBefore(times, cutoff)
			if len(pruned) == 0 {
				delete(rl.entries, k)
			} else {
				rl.entries[k] = pruned
			}
		}
		rl.lastCleanup = now
	}

	times := pruneBefore(rl.entries[key], cutoff)
	if len(times) >= rl.limit {
		rl.entries[key] = times
		return false
	}

	times = append(times, now)
	rl.entries[key] = times
	return true
}

func pruneBefore(times []time.Time, cutoff time.Time) []time.Time {
	idx := 0
	for idx < len(times) && !times[idx].After(cutoff) {
		idx++
	}
	if idx == 0 {
		return times
	}
	if idx == len(times) {
		return nil
	}
	remaining := make([]time.Time, len(times)-idx)
	copy(remaining, times[idx:])
	return remaining
}
