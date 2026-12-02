// Package preview stores previews, spends the daily quota, signs the tokens the
// renderer resubmits, and guards the forwarded POST /render-api.
package preview

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/rationarium/foedus-gateway/internal/account"
	"github.com/rationarium/foedus-gateway/internal/store"
)

// Policy constants.
const (
	TTL                = time.Hour
	DailyLimit         = 10
	DefaultSeed        = 1234
	MaxBody            = 256 << 10
	RatePerMinute      = 60
	UsageRetention     = 14 * 24 * time.Hour
	TombstoneRetention = 24 * time.Hour
	SweepInterval      = time.Minute
	idBytes            = 16
	idLength           = 26
	usageDayFormat     = "2006-01-02"
	rateWindow         = time.Minute
	defaultOutFmt      = "default"
	instructorFlag     = 1
	subjectPrefix      = "github:"
	problemJWTField    = "problemJWT"
)

// Errors Lookup and Create return.
var (
	ErrNotFound = errors.New("preview not found")
	ErrExpired  = errors.New("preview expired")
	ErrQuota    = errors.New("daily preview quota spent")
)

// Forwarder sends a request to the renderer.
type Forwarder interface {
	Forward(w http.ResponseWriter, r *http.Request)
}

// Service owns previews. Now is the clock; every expiry, quota day and sweep
// reads it.
type Service struct {
	Store     *store.Store
	Renderer  Forwarder
	Secret    []byte
	PublicURL string
	Now       func() time.Time

	limiter *limiter
}

// New returns a Service. A nil now uses the wall clock.
func New(st *store.Store, r Forwarder, secret, publicURL string, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{
		Store:     st,
		Renderer:  r,
		Secret:    []byte(secret),
		PublicURL: publicURL,
		Now:       now,
		limiter:   newLimiter(RatePerMinute, rateWindow),
	}
}

// Preview is one stored preview and its owner's GitHub id.
type Preview struct {
	ID        string
	UserID    int64
	GitHubID  int64
	Source    string
	Seed      int
	CreatedAt time.Time
	ExpiresAt time.Time
}

// Created is the result of Create.
type Created struct {
	ID        string
	ExpiresAt time.Time
	Remaining int
}

// LimitFor is the daily preview limit of u: its own when set, else DailyLimit.
func LimitFor(u account.User) int {
	if u.DailyLimit > 0 {
		return u.DailyLimit
	}
	return DailyLimit
}

var idEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

func newID() (string, error) {
	b := make([]byte, idBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return strings.ToLower(idEncoding.EncodeToString(b)), nil
}

func validID(id string) bool {
	if len(id) != idLength {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= '2' && c <= '7') {
			return false
		}
	}
	return true
}

func (s *Service) day(t time.Time) string { return t.UTC().Format(usageDayFormat) }

// Create stores a preview for u and spends one from today's quota (the UTC
// day), or returns ErrQuota when the account's daily limit is spent.
func (s *Service) Create(ctx context.Context, u account.User, source string, seed *int) (Created, error) {
	id, err := newID()
	if err != nil {
		return Created{}, err
	}
	sd := DefaultSeed
	if seed != nil {
		sd = *seed
	}
	now := s.Now().UTC()
	expires := now.Add(TTL)

	tx, err := s.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return Created{}, err
	}
	defer tx.Rollback()

	day := s.day(now)
	var used int
	err = tx.QueryRowContext(ctx, `SELECT previews FROM usage WHERE user_id = ? AND day = ?`, u.ID, day).Scan(&used)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Created{}, err
	}
	limit := LimitFor(u)
	if used >= limit {
		return Created{}, ErrQuota
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO usage (user_id, day, previews) VALUES (?, ?, 1)
		 ON CONFLICT (user_id, day) DO UPDATE SET previews = previews + 1`, u.ID, day); err != nil {
		return Created{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO previews (id, user_id, source, seed, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, u.ID, source, sd, now.Format(store.TimeFormat), expires.Format(store.TimeFormat)); err != nil {
		return Created{}, err
	}
	if err := tx.Commit(); err != nil {
		return Created{}, err
	}
	return Created{ID: id, ExpiresAt: expires, Remaining: limit - used - 1}, nil
}

// Lookup returns the live preview id: ErrNotFound for an unknown id and
// ErrExpired once the preview is past its expiry.
func (s *Service) Lookup(ctx context.Context, id string) (Preview, error) {
	if !validID(id) {
		return Preview{}, ErrNotFound
	}
	var p Preview
	var created, expires string
	err := s.Store.DB.QueryRowContext(ctx,
		`SELECT p.id, p.user_id, u.github_id, p.source, p.seed, p.created_at, p.expires_at
		 FROM previews p JOIN users u ON u.id = p.user_id WHERE p.id = ?`, id).
		Scan(&p.ID, &p.UserID, &p.GitHubID, &p.Source, &p.Seed, &created, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return Preview{}, ErrNotFound
	}
	if err != nil {
		return Preview{}, err
	}
	if p.CreatedAt, err = time.Parse(store.TimeFormat, created); err != nil {
		return Preview{}, err
	}
	if p.ExpiresAt, err = time.Parse(store.TimeFormat, expires); err != nil {
		return Preview{}, err
	}
	if !s.Now().Before(p.ExpiresAt) {
		return p, ErrExpired
	}
	return p, nil
}

// Sweep clears the source of each preview past its expiry, deletes the rows
// still past TombstoneRetention beyond it, and deletes usage rows older than
// UsageRetention. A cleared row stays as a tombstone so its id answers 410.
func (s *Service) Sweep(ctx context.Context) error {
	now := s.Now().UTC()
	if _, err := s.Store.DB.ExecContext(ctx,
		`UPDATE previews SET source = '' WHERE expires_at <= ? AND source <> ''`, now.Format(store.TimeFormat)); err != nil {
		return err
	}
	if _, err := s.Store.DB.ExecContext(ctx,
		`DELETE FROM previews WHERE expires_at <= ?`, now.Add(-TombstoneRetention).Format(store.TimeFormat)); err != nil {
		return err
	}
	if _, err := s.Store.DB.ExecContext(ctx, `DELETE FROM usage WHERE day < ?`, s.day(now.Add(-UsageRetention))); err != nil {
		return err
	}
	s.limiter.prune(now)
	return nil
}

// RunSweeper sweeps every interval until ctx ends.
func (s *Service) RunSweeper(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			_ = s.Sweep(ctx)
		}
	}
}
