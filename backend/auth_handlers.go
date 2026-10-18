package main

import (
	"database/sql"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

type AuthHandlers struct {
	DB  *sql.DB
	Cfg Config
	// Limiter throttles repeated failed password checks; shared with the share
	// link handler so one budget covers both ways of guessing.
	Limiter *failureLimiter
}

type createUserReq struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	IsAdmin  bool   `json:"isAdmin"`
}

type adminFlagReq struct {
	IsAdmin bool `json:"isAdmin"`
}

func NewAuthHandlers(db *sql.DB, cfg Config, limiter *failureLimiter) *AuthHandlers {
	return &AuthHandlers{DB: db, Cfg: cfg, Limiter: limiter}
}

type authReq struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// decoyHash stands in when no account matches, so a sign-in attempt at an
// address that does not exist costs the same bcrypt comparison as one that
// does. It is a hash of a value nothing can supply.
var decoyHash = func() string {
	h, err := bcrypt.GenerateFromPassword([]byte("greynote-decoy"), bcrypt.DefaultCost)
	if err != nil {
		// Only reachable if bcrypt itself is broken; an unparseable hash still
		// fails every comparison, which is the behaviour we want here.
		return "$2a$10$invalid"
	}
	return string(h)
}()

func (h *AuthHandlers) Login(c *gin.Context) {
	var req authReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "bad json"})
		return
	}
	req.Email = strings.TrimSpace(strings.ToLower(req.Email))
	if req.Email == "" || req.Password == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "email+password required"})
		return
	}

	// Checked before the comparison, not after: the bcrypt call is the expensive
	// part, and refusing a caller that has already burned its budget is what
	// keeps a flood of guesses from being a flood of work.
	key := credentialKey(c)
	if h.Limiter.refuseIfLimited(c, key) {
		return
	}

	var userID int64
	var passHash string
	err := h.DB.QueryRow(`SELECT id, password_hash FROM users WHERE email = ?`, req.Email).Scan(&userID, &passHash)
	// An unknown address compares against a throwaway hash rather than bailing
	// out early, so the reply takes the same work either way and does not say
	// which addresses have accounts.
	if err != nil {
		passHash = decoyHash
	}
	if bcrypt.CompareHashAndPassword([]byte(passHash), []byte(req.Password)) != nil || err != nil {
		h.Limiter.fail(key)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid credentials"})
		return
	}
	h.Limiter.succeed(key)

	token, err := randomTokenURLSafe(32)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "token error"})
		return
	}

	expiresAt := formatRFC3339(time.Now().Add(h.Cfg.SessionTTL))
	_, err = h.DB.Exec(
		`INSERT INTO sessions(user_id, token, expires_at, created_at) VALUES(?,?,?,?)`,
		userID, token, expiresAt, nowRFC3339(),
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "db error"})
		return
	}

	// Gin cookie: maxAge in seconds
	maxAge := int(h.Cfg.SessionTTL.Seconds())
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(h.Cfg.CookieName, token, maxAge, "/", "", h.Cfg.CookieSecure, true)

	c.Status(http.StatusNoContent)
}

func (h *AuthHandlers) Logout(c *gin.Context) {
	token, err := c.Cookie(h.Cfg.CookieName)
	if err == nil && strings.TrimSpace(token) != "" {
		_, _ = h.DB.Exec(`DELETE FROM sessions WHERE token = ?`, token)
	}

	c.SetSameSite(http.SameSiteLaxMode)
	// delete cookie: maxAge -1
	c.SetCookie(h.Cfg.CookieName, "", -1, "/", "", h.Cfg.CookieSecure, true)

	c.Status(http.StatusNoContent)
}

func (h *AuthHandlers) Me(c *gin.Context) {
	userID := getUserID(c)

	var email string
	var isAdmin int
	err := h.DB.QueryRow(`SELECT email, is_admin FROM users WHERE id = ?`, userID).Scan(&email, &isAdmin)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"userId":  userID,
		"email":   email,
		"isAdmin": isAdmin == 1,
	})
}

func (h *AuthHandlers) DeleteUserAdmin(c *gin.Context) {
	targetID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || targetID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "bad user id"})
		return
	}

	// safety: do not allow deleting yourself
	if targetID == getUserID(c) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "cannot delete yourself"})
		return
	}

	tx, err := h.DB.Begin()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "db error"})
		return
	}
	defer tx.Rollback()

	// drop the notes from the search index first — it has no foreign keys, so the
	// note text would survive the cascade
	if err := deindexUserNotes(tx, targetID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "db error"})
		return
	}

	// delete share links for notes of this user
	_, _ = tx.Exec(`
		DELETE FROM share_links
		WHERE note_id IN (SELECT id FROM notes WHERE user_id = ?)`,
		targetID,
	)

	// delete notes
	_, _ = tx.Exec(`DELETE FROM notes WHERE user_id = ?`, targetID)

	// delete sessions (if any)
	_, _ = tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, targetID)

	// delete user
	res, err := tx.Exec(`DELETE FROM users WHERE id = ?`, targetID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "db error"})
		return
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}

	if err := tx.Commit(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "db error"})
		return
	}

	c.Status(http.StatusNoContent)
}

func (h *AuthHandlers) CreateUserAdmin(c *gin.Context) {
	var req createUserReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "bad json"})
		return
	}

	req.Email = strings.TrimSpace(strings.ToLower(req.Email))
	if req.Email == "" || len(req.Password) < 6 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "email required, password min 6"})
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "hash error"})
		return
	}

	isAdmin := 0
	if req.IsAdmin {
		isAdmin = 1
	}

	_, err = h.DB.Exec(
		`INSERT INTO users(email, password_hash, is_admin, created_at) VALUES(?,?,?,?)`,
		req.Email, string(hash), isAdmin, nowRFC3339(),
	)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "user exists or db error"})
		return
	}

	c.Status(http.StatusCreated)
}

func (h *AuthHandlers) SetAdminFlag(c *gin.Context) {
	targetID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || targetID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "bad user id"})
		return
	}

	var req adminFlagReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "bad json"})
		return
	}

	// optional safety: prevent demoting yourself
	if targetID == getUserID(c) && !req.IsAdmin {
		c.JSON(http.StatusBadRequest, gin.H{"error": "cannot demote yourself"})
		return
	}

	val := 0
	if req.IsAdmin {
		val = 1
	}

	res, err := h.DB.Exec(`UPDATE users SET is_admin = ? WHERE id = ?`, val, targetID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "db error"})
		return
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}

	c.Status(http.StatusNoContent)
}

func (h *AuthHandlers) ChangePassword(c *gin.Context) {
	userID := getUserID(c)

	var req struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "bad json"})
		return
	}
	if len(req.NewPassword) < 6 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "new password min 6 chars"})
		return
	}

	var hash string
	if err := h.DB.QueryRow(`SELECT password_hash FROM users WHERE id = ?`, userID).Scan(&hash); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.CurrentPassword)) != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "current password is incorrect"})
		return
	}

	newHash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "hash error"})
		return
	}
	if _, err := h.DB.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, string(newHash), userID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "db error"})
		return
	}

	// Changing a password is what someone does when they think another device
	// has their account. Leaving those sessions alive makes the gesture useless,
	// so every session but the one asking is revoked.
	currentToken, _ := c.Cookie(h.Cfg.CookieName)
	_, _ = h.DB.Exec(`DELETE FROM sessions WHERE user_id = ? AND token != ?`, userID, currentToken)

	c.Status(http.StatusNoContent)
}

func (h *AuthHandlers) DeleteAccount(c *gin.Context) {
	userID := getUserID(c)

	var req struct {
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "bad json"})
		return
	}

	var hash string
	if err := h.DB.QueryRow(`SELECT password_hash FROM users WHERE id = ?`, userID).Scan(&hash); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.Password)) != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "password is incorrect"})
		return
	}

	tx, err := h.DB.Begin()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "db error"})
		return
	}
	defer tx.Rollback()

	if err := deindexUserNotes(tx, userID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "db error"})
		return
	}
	_, _ = tx.Exec(`DELETE FROM share_links WHERE note_id IN (SELECT id FROM notes WHERE user_id = ?)`, userID)
	_, _ = tx.Exec(`DELETE FROM note_versions WHERE note_id IN (SELECT id FROM notes WHERE user_id = ?)`, userID)
	_, _ = tx.Exec(`DELETE FROM notes WHERE user_id = ?`, userID)
	_, _ = tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID)
	if _, err := tx.Exec(`DELETE FROM users WHERE id = ?`, userID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "db error"})
		return
	}
	if err := tx.Commit(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "db error"})
		return
	}

	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(h.Cfg.CookieName, "", -1, "/", "", h.Cfg.CookieSecure, true)
	c.Status(http.StatusNoContent)
}

func (h *AuthHandlers) ListSessions(c *gin.Context) {
	userID := getUserID(c)
	currentToken, _ := c.Cookie(h.Cfg.CookieName)

	// Expired rows are dead sessions that nothing has tripped over yet; listing
	// them tells the user they are signed in somewhere they are not.
	rows, err := h.DB.Query(
		`SELECT id, created_at, expires_at, token FROM sessions
		 WHERE user_id = ? AND expires_at > ? ORDER BY created_at DESC`,
		userID, nowRFC3339(),
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "db error"})
		return
	}
	defer rows.Close()

	type sessionDTO struct {
		ID        int64  `json:"id"`
		CreatedAt string `json:"createdAt"`
		ExpiresAt string `json:"expiresAt"`
		IsCurrent bool   `json:"isCurrent"`
	}

	out := []sessionDTO{}
	for rows.Next() {
		var s sessionDTO
		var token string
		if err := rows.Scan(&s.ID, &s.CreatedAt, &s.ExpiresAt, &token); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "db error"})
			return
		}
		s.IsCurrent = token == currentToken
		out = append(out, s)
	}
	c.JSON(http.StatusOK, out)
}

func (h *AuthHandlers) RevokeSession(c *gin.Context) {
	userID := getUserID(c)
	sessionID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || sessionID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "bad session id"})
		return
	}

	res, err := h.DB.Exec(`DELETE FROM sessions WHERE id = ? AND user_id = ?`, sessionID, userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "db error"})
		return
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *AuthHandlers) ListUsersAdmin(c *gin.Context) {
	rows, err := h.DB.Query(`SELECT id, email, is_admin, created_at FROM users ORDER BY id`)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "db error"})
		return
	}
	defer rows.Close()

	type row struct {
		ID        int64  `json:"id"`
		Email     string `json:"email"`
		IsAdmin   bool   `json:"isAdmin"`
		CreatedAt string `json:"createdAt"`
	}

	out := []row{}
	for rows.Next() {
		var r row
		var a int
		if err := rows.Scan(&r.ID, &r.Email, &a, &r.CreatedAt); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "db error"})
			return
		}
		r.IsAdmin = (a == 1)
		out = append(out, r)
	}

	c.JSON(http.StatusOK, out)
}
