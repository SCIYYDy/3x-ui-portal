package auth

import (
	"sync"
	"time"
)

// RateLimiter implements a simple per-key fixed/sliding window rate limiter.
type RateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	entries map[string][]time.Time
	lastGC  time.Time
}

func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	return &RateLimiter{
		limit:   limit,
		window:  window,
		entries: make(map[string][]time.Time),
		lastGC:  time.Now(),
	}
}

func (rl *RateLimiter) Allow(key string) bool {
	return rl.AllowAt(key, time.Now())
}

func (rl *RateLimiter) AllowAt(key string, now time.Time) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	cutoff := now.Add(-rl.window)
	if now.Sub(rl.lastGC) > rl.window*2 {
		for k, times := range rl.entries {
			kept := filterAfter(times, cutoff)
			if len(kept) == 0 {
				delete(rl.entries, k)
			} else {
				rl.entries[k] = kept
			}
		}
		rl.lastGC = now
	}

	kept := filterAfter(rl.entries[key], cutoff)
	if len(kept) >= rl.limit {
		rl.entries[key] = kept
		return false
	}
	rl.entries[key] = append(kept, now)
	return true
}

func filterAfter(times []time.Time, cutoff time.Time) []time.Time {
	if len(times) == 0 {
		return nil
	}
	idx := 0
	for idx < len(times) && !times[idx].After(cutoff) {
		idx++
	}
	if idx == len(times) {
		return nil
	}
	return times[idx:]
}
