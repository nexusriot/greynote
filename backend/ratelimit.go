package main

import (
	"log"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// maxLimiterKeys bounds how many keys the limiter tracks at once.
//
// Every distinct client address that fails a check takes a slot, so an attacker
// spraying from a wide range would otherwise grow the map without end. Ten
// thousand live windows is well under a megabyte and far more addresses than a
// self-hosted instance sees.
const maxLimiterKeys = 10000

// failureWindow is one key's run of recent failures.
type failureWindow struct {
	count int
	until time.Time
}

// failureLimiter throttles repeated failed credential checks.
//
// It counts failures rather than requests: signing in correctly costs nothing,
// and a person who mistypes a password twice is not slowed down. Once a key has
// failed Max times inside Window it is refused until that window runs out.
//
// The point is not only to make guessing slow. Every attempt costs a bcrypt
// comparison — tens of milliseconds of CPU held by a request goroutine — so a
// few hundred concurrent guesses are a denial of service whether or not any of
// them is right.
//
// In-process and per-instance on purpose: GreyNote is one binary with one
// SQLite file, and a shared store would be the only thing in the deployment
// that needed coordinating.
type failureLimiter struct {
	mu      sync.Mutex
	windows map[string]*failureWindow
	max     int
	window  time.Duration
	// now is swapped out in tests; nothing else should set it.
	now func() time.Time
}

// newFailureLimiter returns a limiter allowing max failures per window. A max of
// zero or less disables it, and every call then reports "allowed".
func newFailureLimiter(max int, window time.Duration) *failureLimiter {
	return &failureLimiter{
		windows: map[string]*failureWindow{},
		max:     max,
		window:  window,
		now:     time.Now,
	}
}

func (l *failureLimiter) enabled() bool {
	return l != nil && l.max > 0 && l.window > 0
}

// retryAfter reports how long a key must wait, or zero when it may try now.
func (l *failureLimiter) retryAfter(key string) time.Duration {
	if !l.enabled() {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	w := l.windows[key]
	if w == nil {
		return 0
	}
	now := l.now()
	if !now.Before(w.until) {
		delete(l.windows, key)
		return 0
	}
	if w.count < l.max {
		return 0
	}
	return w.until.Sub(now)
}

// fail records one failed check against a key.
func (l *failureLimiter) fail(key string) {
	if !l.enabled() {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	w := l.windows[key]
	if w == nil || !now.Before(w.until) {
		// The window is measured from the first failure in a run, so a steady
		// drip of guesses cannot keep pushing the deadline out of reach.
		l.evictIfFullLocked(now)
		l.windows[key] = &failureWindow{count: 1, until: now.Add(l.window)}
		return
	}
	w.count++
	if w.count == l.max {
		log.Printf("rate limit: %q reached %d failed attempts, refused until %s",
			key, l.max, w.until.UTC().Format(time.RFC3339))
	}
}

// succeed clears a key's history: the caller proved it is not guessing.
func (l *failureLimiter) succeed(key string) {
	if !l.enabled() {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.windows, key)
}

// evictIfFullLocked makes room for a new key. Expired windows go first; if they
// were all still live, the one closest to expiring is dropped.
func (l *failureLimiter) evictIfFullLocked(now time.Time) {
	if len(l.windows) < maxLimiterKeys {
		return
	}
	for key, w := range l.windows {
		if !now.Before(w.until) {
			delete(l.windows, key)
		}
	}
	if len(l.windows) < maxLimiterKeys {
		return
	}
	var oldestKey string
	var oldest time.Time
	for key, w := range l.windows {
		if oldestKey == "" || w.until.Before(oldest) {
			oldestKey, oldest = key, w.until
		}
	}
	delete(l.windows, oldestKey)
}

// sweep drops windows that have run out. Called on a ticker so a quiet server
// does not hold yesterday's addresses.
func (l *failureLimiter) sweep() {
	if !l.enabled() {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	for key, w := range l.windows {
		if !now.Before(w.until) {
			delete(l.windows, key)
		}
	}
}

func startLimiterSweeper(l *failureLimiter) {
	if !l.enabled() {
		log.Printf("credential rate limiting disabled — login and share passwords may be guessed without limit")
		return
	}
	every := l.window
	if every < time.Minute {
		every = time.Minute
	}
	go func() {
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for range ticker.C {
			l.sweep()
		}
	}()
}

// refuseIfLimited answers 429 and reports true when any of the keys is out of
// budget. Keys are checked together so one caller can be limited both by where
// it is coming from and by what it is trying to open.
func (l *failureLimiter) refuseIfLimited(c *gin.Context, keys ...string) bool {
	var longest time.Duration
	for _, key := range keys {
		if wait := l.retryAfter(key); wait > longest {
			longest = wait
		}
	}
	if longest <= 0 {
		return false
	}

	seconds := int(longest.Seconds()) + 1
	c.Header("Retry-After", strconv.Itoa(seconds))
	c.JSON(http.StatusTooManyRequests, gin.H{
		"error":      "too many failed attempts — try again later",
		"retryAfter": seconds,
	})
	c.Abort()
	return true
}

func (l *failureLimiter) failAll(keys ...string) {
	for _, key := range keys {
		l.fail(key)
	}
}

func (l *failureLimiter) succeedAll(keys ...string) {
	for _, key := range keys {
		l.succeed(key)
	}
}

// credentialKey is the per-caller budget. Login and the share-password check
// share it: both are a password guess against this server, and an attacker who
// exhausts one should not simply move to the other.
func credentialKey(c *gin.Context) string {
	return "cred:" + c.ClientIP()
}

// shareKey is the per-link budget, which does not depend on where the guess
// came from — the whole point of a share token is that anyone may hold it, so
// an address-only limit would let a spread-out guess at one note through.
func shareKey(token string) string {
	return "share:" + token
}
