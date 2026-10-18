package main

import (
	"database/sql"
	"log"
	"time"
)

// purgeExpiredSessions deletes session rows that are past their expiry.
//
// AuthRequired already refuses an expired token, but it only ever sees tokens
// someone still presents: a session from a device that was wiped or simply left
// alone is never touched again, so without this the table grows for the life of
// the install and keeps a usable-looking token in it.
func purgeExpiredSessions(db *sql.DB) (int64, error) {
	res, err := db.Exec(`DELETE FROM sessions WHERE expires_at <= ?`, nowRFC3339())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// startSessionSweeper clears expired sessions at startup and then daily.
func startSessionSweeper(db *sql.DB) {
	sweep := func() {
		n, err := purgeExpiredSessions(db)
		if err != nil {
			log.Printf("session sweep failed: %v", err)
			return
		}
		if n > 0 {
			log.Printf("session sweep removed %d expired session(s)", n)
		}
	}
	sweep()

	go func() {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			sweep()
		}
	}()
}
