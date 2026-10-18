package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

// ---- the limiter on its own ------------------------------------------------

func TestLimiterRefusesAfterItsBudget(t *testing.T) {
	clock := time.Now()
	l := newFailureLimiter(3, time.Minute)
	l.now = func() time.Time { return clock }

	for i := 0; i < 2; i++ {
		l.fail("k")
		if wait := l.retryAfter("k"); wait != 0 {
			t.Fatalf("refused after %d failures, budget is 3", i+1)
		}
	}
	l.fail("k")
	if wait := l.retryAfter("k"); wait <= 0 {
		t.Fatal("the third failure should have used the budget up")
	}
}

func TestLimiterForgetsOnceTheWindowPasses(t *testing.T) {
	clock := time.Now()
	l := newFailureLimiter(2, time.Minute)
	l.now = func() time.Time { return clock }

	l.fail("k")
	l.fail("k")
	if l.retryAfter("k") <= 0 {
		t.Fatal("expected to be refused")
	}

	clock = clock.Add(time.Minute + time.Second)
	if wait := l.retryAfter("k"); wait != 0 {
		t.Fatalf("still refused %v after the window ended", wait)
	}
}

// The window runs from the first failure of a run, so a steady drip cannot keep
// pushing the deadline away and guess forever.
func TestLimiterWindowDoesNotSlideForward(t *testing.T) {
	start := time.Now()
	clock := start
	l := newFailureLimiter(5, time.Minute)
	l.now = func() time.Time { return clock }

	for i := 0; i < 5; i++ {
		l.fail("k")
		clock = clock.Add(10 * time.Second)
	}
	// 50s in: refused, and the deadline is still 60s from the first failure.
	wait := l.retryAfter("k")
	if wait <= 0 {
		t.Fatal("expected to be refused")
	}
	if wait > 11*time.Second {
		t.Fatalf("retry-after is %v, the window should not have moved", wait)
	}
}

func TestLimiterClearsAKeyOnSuccess(t *testing.T) {
	l := newFailureLimiter(2, time.Minute)
	l.fail("k")
	l.fail("k")
	if l.retryAfter("k") <= 0 {
		t.Fatal("expected to be refused")
	}
	l.succeed("k")
	if wait := l.retryAfter("k"); wait != 0 {
		t.Fatalf("a correct password should clear the history, got %v", wait)
	}
}

func TestLimiterZeroBudgetIsDisabled(t *testing.T) {
	l := newFailureLimiter(0, time.Minute)
	for i := 0; i < 100; i++ {
		l.fail("k")
	}
	if l.retryAfter("k") != 0 {
		t.Error("a zero budget means no limiting at all")
	}
	if l.enabled() {
		t.Error("enabled() should report false")
	}
}

// A spray from many addresses must not grow the map without end.
func TestLimiterBoundsHowManyKeysItHolds(t *testing.T) {
	l := newFailureLimiter(5, time.Hour)
	for i := 0; i < maxLimiterKeys+500; i++ {
		l.fail(fmt.Sprintf("cred:10.0.%d.%d", i/256, i%256))
	}
	if len(l.windows) > maxLimiterKeys {
		t.Fatalf("holding %d keys, cap is %d", len(l.windows), maxLimiterKeys)
	}
}

func TestLimiterSweepDropsFinishedWindows(t *testing.T) {
	clock := time.Now()
	l := newFailureLimiter(2, time.Minute)
	l.now = func() time.Time { return clock }

	l.fail("a")
	l.fail("b")
	clock = clock.Add(2 * time.Minute)
	l.fail("c")
	l.sweep()

	if _, ok := l.windows["a"]; ok {
		t.Error("an expired window survived the sweep")
	}
	if _, ok := l.windows["c"]; !ok {
		t.Error("the sweep took a live window with it")
	}
}

// ---- over the real routes --------------------------------------------------

// account creates a user whose password is known, for tests that sign in for real.
func (e *testEnv) account(email, password string) {
	e.t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.DB.Exec(
		`INSERT INTO users(email, password_hash, is_admin, created_at) VALUES(?,?,0,?)`,
		email, string(hash), nowRFC3339()); err != nil {
		e.t.Fatal(err)
	}
}

// from runs a request as if it arrived from remoteAddr, which is what the
// limiter keys on.
func (e *testEnv) from(remoteAddr, method, path string, body any, headers ...[2]string) *response {
	e.t.Helper()

	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}

	var req *http.Request
	if reader != nil {
		req = httptest.NewRequest(method, path, reader)
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	req.RemoteAddr = remoteAddr
	for _, h := range headers {
		req.Header.Set(h[0], h[1])
	}

	rec := httptest.NewRecorder()
	e.Router.ServeHTTP(rec, req)
	return &response{t: e.t, Code: rec.Code, Body: rec.Body.Bytes(), Header: rec.Header()}
}

func (e *testEnv) badLogin(remoteAddr string) *response {
	e.t.Helper()
	return e.from(remoteAddr, http.MethodPost, "/api/login",
		gin.H{"email": "rate@example.com", "password": "wrong-password"})
}

func newRateLimitedEnv(t *testing.T, max int) *testEnv {
	t.Helper()
	return newTestEnvWithConfig(t, func(cfg *Config) {
		cfg.LoginRateLimit = max
		cfg.LoginRateWindow = 15 * time.Minute
	})
}

func TestLoginIsRefusedAfterRepeatedFailures(t *testing.T) {
	env := newRateLimitedEnv(t, 3)
	env.account("rate@example.com", "correct-horse")

	for i := 0; i < 3; i++ {
		env.badLogin("203.0.113.5:1111").expect(http.StatusUnauthorized)
	}

	res := env.badLogin("203.0.113.5:1111").expect(http.StatusTooManyRequests)
	if res.Header.Get("Retry-After") == "" {
		t.Error("a 429 should say when to come back")
	}

	// Even the right password is refused while the budget is spent: the point is
	// to stop the guessing, and a guess that lands must not be the exception.
	env.from("203.0.113.5:1111", http.MethodPost, "/api/login",
		gin.H{"email": "rate@example.com", "password": "correct-horse"}).
		expect(http.StatusTooManyRequests)
}

func TestRateLimitIsPerCaller(t *testing.T) {
	env := newRateLimitedEnv(t, 2)
	env.account("rate@example.com", "correct-horse")

	env.badLogin("203.0.113.5:1111").expect(http.StatusUnauthorized)
	env.badLogin("203.0.113.5:1111").expect(http.StatusUnauthorized)
	env.badLogin("203.0.113.5:1111").expect(http.StatusTooManyRequests)

	// Someone else's budget is their own.
	env.badLogin("198.51.100.9:2222").expect(http.StatusUnauthorized)
}

func TestSigningInSuccessfullyClearsTheBudget(t *testing.T) {
	env := newRateLimitedEnv(t, 3)
	env.account("rate@example.com", "correct-horse")

	env.badLogin("203.0.113.5:1111").expect(http.StatusUnauthorized)
	env.badLogin("203.0.113.5:1111").expect(http.StatusUnauthorized)

	env.from("203.0.113.5:1111", http.MethodPost, "/api/login",
		gin.H{"email": "rate@example.com", "password": "correct-horse"}).
		expect(http.StatusNoContent)

	// The two mistypes before it are forgotten, so three more are available.
	for i := 0; i < 3; i++ {
		env.badLogin("203.0.113.5:1111").expect(http.StatusUnauthorized)
	}
}

// X-Forwarded-For is a request header like any other. Believed by default, it
// would let a caller mint a fresh budget for every guess.
func TestForwardedForCannotMintFreshBudgets(t *testing.T) {
	env := newRateLimitedEnv(t, 2)
	env.account("rate@example.com", "correct-horse")

	spoof := func(value string) *response {
		return env.from("203.0.113.5:1111", http.MethodPost, "/api/login",
			gin.H{"email": "rate@example.com", "password": "wrong-password"},
			[2]string{"X-Forwarded-For", value})
	}

	spoof("1.1.1.1").expect(http.StatusUnauthorized)
	spoof("2.2.2.2").expect(http.StatusUnauthorized)
	spoof("3.3.3.3").expect(http.StatusTooManyRequests)
}

// Behind a proxy the forwarded address is the only real one, so a deployment
// that names its proxy gets per-visitor budgets back.
func TestForwardedForIsUsedWhenTheProxyIsTrusted(t *testing.T) {
	env := newTestEnvWithConfig(t, func(cfg *Config) {
		cfg.LoginRateLimit = 2
		cfg.LoginRateWindow = 15 * time.Minute
		cfg.TrustedProxies = []string{"203.0.113.0/24"}
	})
	env.account("rate@example.com", "correct-horse")

	behind := func(value string) *response {
		return env.from("203.0.113.5:1111", http.MethodPost, "/api/login",
			gin.H{"email": "rate@example.com", "password": "wrong-password"},
			[2]string{"X-Forwarded-For", value})
	}

	behind("1.1.1.1").expect(http.StatusUnauthorized)
	behind("1.1.1.1").expect(http.StatusUnauthorized)
	behind("1.1.1.1").expect(http.StatusTooManyRequests)
	// A different visitor through the same proxy is not caught by it.
	behind("2.2.2.2").expect(http.StatusUnauthorized)
}

// ---- share links -----------------------------------------------------------

// sharedNoteWithPassword returns the token of a share link protected by password.
func (e *testEnv) sharedNoteWithPassword(cookie *http.Cookie, password string) string {
	e.t.Helper()

	id := e.createNote(cookie, "Shared", "secret body", "")
	var out struct {
		Token string `json:"token"`
	}
	e.do(http.MethodPost, fmt.Sprintf("/api/notes/%d/share", id), gin.H{}, cookie).
		expect(http.StatusOK).decode(&out)
	e.do(http.MethodPut, fmt.Sprintf("/api/notes/%d/share/password", id),
		gin.H{"password": password}, cookie).expect(http.StatusNoContent)
	return out.Token
}

func TestSharePasswordGuessesAreRefusedAfterTheBudget(t *testing.T) {
	env := newRateLimitedEnv(t, 3)
	_, cookie := env.user("sharer@example.com")
	token := env.sharedNoteWithPassword(cookie, "the-real-one")

	guess := func(addr, pw string) *response {
		return env.from(addr, http.MethodGet, "/api/share/"+token, nil,
			[2]string{"X-Share-Password", pw})
	}

	for i := 0; i < 3; i++ {
		guess("203.0.113.5:1111", "nope").expect(http.StatusForbidden)
	}
	guess("203.0.113.5:1111", "nope").expect(http.StatusTooManyRequests)
}

// A share token is meant to be passed around, so guesses at one link arrive
// from everywhere; the link needs a budget that is not tied to an address.
func TestShareLinkHasItsOwnBudgetAcrossAddresses(t *testing.T) {
	env := newRateLimitedEnv(t, 3)
	_, cookie := env.user("sharer2@example.com")
	token := env.sharedNoteWithPassword(cookie, "the-real-one")

	for i := 0; i < 3; i++ {
		env.from(fmt.Sprintf("198.51.100.%d:2222", i), http.MethodGet, "/api/share/"+token, nil,
			[2]string{"X-Share-Password", "nope"}).expect(http.StatusForbidden)
	}

	env.from("198.51.100.200:2222", http.MethodGet, "/api/share/"+token, nil,
		[2]string{"X-Share-Password", "nope"}).expect(http.StatusTooManyRequests)
}

// Both are a password guess at this server, so exhausting one must not leave
// the other open.
func TestLoginAndSharePasswordDrawOnOneBudget(t *testing.T) {
	env := newRateLimitedEnv(t, 3)
	_, cookie := env.user("sharer3@example.com")
	env.account("rate@example.com", "correct-horse")
	token := env.sharedNoteWithPassword(cookie, "the-real-one")

	for i := 0; i < 3; i++ {
		env.badLogin("203.0.113.5:1111").expect(http.StatusUnauthorized)
	}

	env.from("203.0.113.5:1111", http.MethodGet, "/api/share/"+token, nil,
		[2]string{"X-Share-Password", "nope"}).expect(http.StatusTooManyRequests)
}

// A share link with no password is a public URL; nothing is being guessed, so
// reading one repeatedly must not run into the limiter.
func TestOpenShareLinksAreNotRateLimited(t *testing.T) {
	env := newRateLimitedEnv(t, 2)
	_, cookie := env.user("sharer4@example.com")

	id := env.createNote(cookie, "Public", "body", "")
	var out struct {
		Token string `json:"token"`
	}
	env.do(http.MethodPost, fmt.Sprintf("/api/notes/%d/share", id), gin.H{}, cookie).
		expect(http.StatusOK).decode(&out)

	for i := 0; i < 10; i++ {
		env.from("203.0.113.5:1111", http.MethodGet, "/api/share/"+out.Token, nil).
			expect(http.StatusOK)
	}
}

func TestRateLimitOffMeansUnlimitedAttempts(t *testing.T) {
	env := newRateLimitedEnv(t, 0)
	env.account("rate@example.com", "correct-horse")

	for i := 0; i < 25; i++ {
		env.badLogin("203.0.113.5:1111").expect(http.StatusUnauthorized)
	}
}

// Sign-in must not become a way to ask which addresses have accounts.
func TestUnknownAccountAnswersLikeAWrongPassword(t *testing.T) {
	env := newRateLimitedEnv(t, 50)
	env.account("rate@example.com", "correct-horse")

	missing := env.from("203.0.113.5:1111", http.MethodPost, "/api/login",
		gin.H{"email": "nobody@example.com", "password": "whatever"}).
		expect(http.StatusUnauthorized)
	wrong := env.badLogin("198.51.100.9:2222").expect(http.StatusUnauthorized)

	if string(missing.Body) != string(wrong.Body) {
		t.Errorf("replies differ: unknown account %q, wrong password %q", missing.Body, wrong.Body)
	}
}
