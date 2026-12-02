package account

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/rationarium/foedus-gateway/internal/store"
)

// TokenLifetime is how long a gateway token stays valid.
const TokenLifetime = 30 * 24 * time.Hour

// ErrNoUser is returned when a login has no user row.
var ErrNoUser = errors.New("no such user")

// UserRow is a user with the timestamps the operator lists.
type UserRow struct {
	User
	CreatedAt  string
	LastSeenAt string
}

// UpsertUser records a sign-in: the user is created on first sight, its login
// refreshed and last_seen_at moved on every later one.
func UpsertUser(s *store.Store, githubID int64, login string) (User, error) {
	now := store.Now()
	var u User
	var blocked sql.NullString
	err := s.DB.QueryRow(`
		INSERT INTO users (github_id, login, created_at, last_seen_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(github_id) DO UPDATE SET login = excluded.login, last_seen_at = excluded.last_seen_at
		RETURNING id, github_id, login, blocked_at`,
		githubID, login, now, now).Scan(&u.ID, &u.GitHubID, &u.Login, &blocked)
	u.Blocked = blocked.Valid
	return u, err
}

// UserByID loads a user.
func UserByID(s *store.Store, id int64) (User, error) {
	return scanUser(s.DB.QueryRow(`SELECT id, github_id, login, blocked_at FROM users WHERE id = ?`, id))
}

// sessionUser loads a user with the time before which its session cookies are
// refused (the zero time when none is set).
func sessionUser(s *store.Store, id int64) (User, time.Time, error) {
	var u User
	var blocked, validAfter sql.NullString
	err := s.DB.QueryRow(`SELECT id, github_id, login, blocked_at, sessions_valid_after FROM users WHERE id = ?`, id).
		Scan(&u.ID, &u.GitHubID, &u.Login, &blocked, &validAfter)
	if errors.Is(err, sql.ErrNoRows) {
		return u, time.Time{}, ErrNoUser
	}
	if err != nil {
		return u, time.Time{}, err
	}
	u.Blocked = blocked.Valid
	var after time.Time
	if validAfter.Valid {
		if after, err = time.Parse(time.RFC3339Nano, validAfter.String); err != nil {
			return u, time.Time{}, fmt.Errorf("sessions_valid_after %q: %w", validAfter.String, err)
		}
	}
	return u, after, nil
}

// RevokeSessions refuses every session cookie issued to the user before now.
func RevokeSessions(s *store.Store, id int64) error {
	_, err := s.DB.Exec(`UPDATE users SET sessions_valid_after = ? WHERE id = ?`,
		time.Now().UTC().Format(time.RFC3339Nano), id)
	return err
}

// UserByLogin loads a user by GitHub login, ignoring case as GitHub does.
func UserByLogin(s *store.Store, login string) (User, error) {
	return scanUser(s.DB.QueryRow(`SELECT id, github_id, login, blocked_at FROM users WHERE login = ? COLLATE NOCASE`, login))
}

func scanUser(row *sql.Row) (User, error) {
	var u User
	var blocked sql.NullString
	err := row.Scan(&u.ID, &u.GitHubID, &u.Login, &blocked)
	if errors.Is(err, sql.ErrNoRows) {
		return u, ErrNoUser
	}
	u.Blocked = blocked.Valid
	return u, err
}

// SetBlocked blocks or unblocks the user with the given login.
func SetBlocked(s *store.Store, login string, blocked bool) error {
	var res sql.Result
	var err error
	if blocked {
		res, err = s.DB.Exec(`UPDATE users SET blocked_at = ? WHERE login = ? COLLATE NOCASE`, store.Now(), login)
	} else {
		res, err = s.DB.Exec(`UPDATE users SET blocked_at = NULL WHERE login = ? COLLATE NOCASE`, login)
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoUser
	}
	return nil
}

// ListUsers returns every user, oldest first.
func ListUsers(s *store.Store) ([]UserRow, error) {
	rows, err := s.DB.Query(`SELECT id, github_id, login, blocked_at, created_at, last_seen_at FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserRow
	for rows.Next() {
		var r UserRow
		var blocked sql.NullString
		if err := rows.Scan(&r.ID, &r.GitHubID, &r.Login, &blocked, &r.CreatedAt, &r.LastSeenAt); err != nil {
			return nil, err
		}
		r.Blocked = blocked.Valid
		out = append(out, r)
	}
	return out, rows.Err()
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// MintToken creates a gateway token for the user: 32 random bytes, returned
// once and stored only as its SHA-256 hex.
func MintToken(s *store.Store, userID int64) (string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	now := time.Now().UTC()
	expires := now.Add(TokenLifetime)
	_, err := s.DB.Exec(`INSERT INTO tokens (hash, user_id, created_at, expires_at) VALUES (?, ?, ?, ?)`,
		hashToken(token), userID, now.Format(store.TimeFormat), expires.Format(store.TimeFormat))
	if err != nil {
		return "", time.Time{}, err
	}
	return token, expires, nil
}

// UserForToken resolves a gateway token to its user, stamping last_used_at.
// An unknown or expired token reports ok = false.
func UserForToken(s *store.Store, token string) (User, bool, error) {
	var userID int64
	var expires string
	err := s.DB.QueryRow(`SELECT user_id, expires_at FROM tokens WHERE hash = ?`, hashToken(token)).Scan(&userID, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, err
	}
	exp, err := time.Parse(store.TimeFormat, expires)
	if err != nil {
		return User{}, false, fmt.Errorf("token expiry %q: %w", expires, err)
	}
	if !time.Now().Before(exp) {
		return User{}, false, nil
	}
	if _, err := s.DB.Exec(`UPDATE tokens SET last_used_at = ? WHERE hash = ?`, store.Now(), hashToken(token)); err != nil {
		return User{}, false, err
	}
	u, err := UserByID(s, userID)
	if err != nil {
		return User{}, false, err
	}
	return u, true, nil
}

// RevokeToken deletes a gateway token.
func RevokeToken(s *store.Store, token string) error {
	_, err := s.DB.Exec(`DELETE FROM tokens WHERE hash = ?`, hashToken(token))
	return err
}
