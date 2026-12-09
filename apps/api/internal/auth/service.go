// Package auth handles users, passwords and sessions.
//
// Tokens are opaque random values; the database holds only their hashes, so a
// session can be revoked at once and a database leak does not yield usable
// tokens.
package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"matchpoint/apps/api/internal/httpx"
	"matchpoint/apps/api/internal/ids"
	"matchpoint/apps/api/internal/store"
)

// Concurrent refreshes from one browser (two tabs) are not treated as theft if
// they arrive within this window of the rotation.
const reuseGrace = 10 * time.Second

// Config sets token lifetimes.
type Config struct {
	AccessTTL  time.Duration
	RefreshTTL time.Duration
}

// Service is the authentication logic.
type Service struct {
	db     *pgxpool.Pool
	config Config
	// Verified against when the email is unknown, so that response time does
	// not reveal which emails are registered.
	decoy string
}

// NewService prepares the service.
func NewService(db *pgxpool.Pool, config Config) (*Service, error) {
	decoy, err := HashPassword(ids.Token())
	if err != nil {
		return nil, err
	}
	return &Service{db: db, config: config, decoy: decoy}, nil
}

// Profile is the public view of a user.
type Profile struct {
	ID          string    `json:"id"`
	Email       string    `json:"email"`
	DisplayName string    `json:"displayName"`
	Role        string    `json:"role" enum:"user,admin"`
	Status      string    `json:"status" enum:"active,disabled"`
	AccountID   string    `json:"accountId,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
}

// Tokens is a freshly issued pair.
type Tokens struct {
	Access          string
	Refresh         string
	AccessExpiresAt time.Time
	RefreshExpires  time.Time
}

func validateEmail(email string) (string, error) {
	email = strings.TrimSpace(email)
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email || len(email) > 254 {
		return "", httpx.ErrInvalidRequest.Msg("enter a valid email address")
	}
	return strings.ToLower(email), nil
}

func validatePassword(password string) error {
	if utf8.RuneCountInString(password) < 10 || len(password) > 128 {
		return httpx.ErrInvalidRequest.Msg("the password must be 10 to 128 characters")
	}
	return nil
}

// Register creates a user and the identity half of their trading account.
func (s *Service) Register(ctx context.Context, email, displayName, password, role string) (Profile, error) {
	email, err := validateEmail(email)
	if err != nil {
		return Profile{}, err
	}
	displayName = strings.TrimSpace(displayName)
	if n := utf8.RuneCountInString(displayName); n < 1 || n > 60 {
		return Profile{}, httpx.ErrInvalidRequest.Msg("the display name must be 1 to 60 characters")
	}
	if err := validatePassword(password); err != nil {
		return Profile{}, err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return Profile{}, err
	}

	profile := Profile{ID: ids.UUID(), Email: email, DisplayName: displayName, Role: role, Status: "active"}
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`INSERT INTO users (id, email, display_name, password_hash, role) VALUES ($1, $2, $3, $4, $5) RETURNING created_at`,
			profile.ID, email, displayName, hash, role).Scan(&profile.CreatedAt)
		if err != nil {
			return err
		}
		if role != "user" {
			return nil // administrators do not trade
		}
		profile.AccountID = ids.UUID()
		_, err = tx.Exec(ctx, `INSERT INTO accounts (id, user_id) VALUES ($1, $2)`, profile.AccountID, profile.ID)
		return err
	})
	if store.IsUniqueViolation(err) {
		return Profile{}, httpx.ErrEmailTaken
	}
	return profile, err
}

// EnsureAdmin creates the bootstrap administrator if the email is unused.
func (s *Service) EnsureAdmin(ctx context.Context, email, password string) error {
	_, err := s.Register(ctx, email, "Administrator", password, "admin")
	if errors.Is(err, httpx.ErrEmailTaken) {
		return nil
	}
	return err
}

// Login checks credentials and starts a session.
func (s *Service) Login(ctx context.Context, email, password, userAgent string) (Profile, Tokens, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	var userID, hash, status string
	err := s.db.QueryRow(ctx,
		`SELECT id, password_hash, status FROM users WHERE lower(email) = $1`, email).Scan(&userID, &hash, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		_, _ = VerifyPassword(password, s.decoy)
		return Profile{}, Tokens{}, httpx.ErrInvalidCredentials
	}
	if err != nil {
		return Profile{}, Tokens{}, err
	}
	if len(password) > 128 {
		return Profile{}, Tokens{}, httpx.ErrInvalidCredentials
	}
	ok, err := VerifyPassword(password, hash)
	if err != nil {
		return Profile{}, Tokens{}, err
	}
	if !ok || status != "active" {
		return Profile{}, Tokens{}, httpx.ErrInvalidCredentials
	}
	var tokens Tokens
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		tokens, err = s.issue(ctx, tx, userID, ids.UUID(), userAgent)
		return err
	})
	if err != nil {
		return Profile{}, Tokens{}, err
	}
	profile, err := s.Profile(ctx, userID)
	return profile, tokens, err
}

func (s *Service) issue(ctx context.Context, tx pgx.Tx, userID, family, userAgent string) (Tokens, error) {
	now := time.Now()
	tokens := Tokens{
		Access:          ids.Token(),
		Refresh:         ids.Token(),
		AccessExpiresAt: now.Add(s.config.AccessTTL),
		RefreshExpires:  now.Add(s.config.RefreshTTL),
	}
	if len(userAgent) > 200 {
		userAgent = userAgent[:200]
	}
	_, err := tx.Exec(ctx, `INSERT INTO sessions
		(id, user_id, family_id, access_hash, refresh_hash, access_expires_at, refresh_expires_at, user_agent)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		ids.UUID(), userID, family, hashToken(tokens.Access), hashToken(tokens.Refresh),
		tokens.AccessExpiresAt, tokens.RefreshExpires, strings.ToValidUTF8(userAgent, ""))
	return tokens, err
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// Refresh rotates a refresh token. Presenting an already rotated token means it
// was copied, so the whole family of sessions is revoked.
func (s *Service) Refresh(ctx context.Context, refresh, userAgent string) (Profile, Tokens, error) {
	var tokens Tokens
	var userID string
	var reused bool
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var id, family, status string
		var expires time.Time
		var rotated, revoked *time.Time
		err := tx.QueryRow(ctx, `SELECT s.id, s.user_id, s.family_id, s.refresh_expires_at, s.rotated_at, s.revoked_at, u.status
			FROM sessions s JOIN users u ON u.id = s.user_id
			WHERE s.refresh_hash = $1 FOR UPDATE OF s`, hashToken(refresh)).
			Scan(&id, &userID, &family, &expires, &rotated, &revoked, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.ErrUnauthenticated
		}
		if err != nil {
			return err
		}
		if revoked != nil || status != "active" || time.Now().After(expires) {
			return httpx.ErrUnauthenticated
		}
		if rotated != nil {
			if time.Since(*rotated) < reuseGrace {
				return httpx.ErrUnauthenticated
			}
			reused = true
			_, err := tx.Exec(ctx, `UPDATE sessions SET revoked_at = now() WHERE family_id = $1 AND revoked_at IS NULL`, family)
			return err // commit the revocation
		}
		if _, err := tx.Exec(ctx, `UPDATE sessions SET rotated_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		tokens, err = s.issue(ctx, tx, userID, family, userAgent)
		return err
	})
	if err != nil {
		return Profile{}, Tokens{}, err
	}
	if reused {
		slog.Warn("refresh token reuse; session family revoked", "user_id", userID)
		return Profile{ID: userID}, Tokens{}, ErrReused
	}
	profile, err := s.Profile(ctx, userID)
	return profile, tokens, err
}

// ErrReused marks refresh token theft detection.
var ErrReused = httpx.ErrUnauthenticated.Msg("this session was revoked, sign in again")

// Logout revokes every session descended from the same sign-in.
func (s *Service) Logout(ctx context.Context, refresh, access string) error {
	_, err := s.db.Exec(ctx, `UPDATE sessions SET revoked_at = now()
		WHERE revoked_at IS NULL AND family_id IN
		  (SELECT family_id FROM sessions WHERE refresh_hash = $1 OR access_hash = $2)`,
		hashToken(refresh), hashToken(access))
	return err
}

// Authenticate resolves an access token. It returns the token's expiry for
// long lived connections.
func (s *Service) Authenticate(ctx context.Context, access string) (httpx.Principal, time.Time, error) {
	if access == "" || len(access) > 128 {
		return httpx.Principal{}, time.Time{}, httpx.ErrUnauthenticated
	}
	var p httpx.Principal
	var expires time.Time
	// A rotated session's access token stays valid until it expires; only
	// revocation (logout or detected theft) cuts it off early.
	err := s.db.QueryRow(ctx, `SELECT s.id, u.id, u.email, u.role, coalesce(a.id::text, ''), s.access_expires_at
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		LEFT JOIN accounts a ON a.user_id = u.id
		WHERE s.access_hash = $1 AND s.revoked_at IS NULL AND s.access_expires_at > now() AND u.status = 'active'`,
		hashToken(access)).Scan(&p.SessionID, &p.UserID, &p.Email, &p.Role, &p.AccountID, &expires)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, expires, httpx.ErrUnauthenticated
	}
	return p, expires, err
}

// SessionActive reports whether a session is still unrevoked.
func (s *Service) SessionActive(ctx context.Context, sessionID string) (bool, error) {
	var active bool
	err := s.db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM sessions WHERE id = $1 AND revoked_at IS NULL)`, sessionID).Scan(&active)
	return active, err
}

// Profile loads a user's public view.
func (s *Service) Profile(ctx context.Context, userID string) (Profile, error) {
	var p Profile
	err := s.db.QueryRow(ctx, `SELECT u.id, u.email, u.display_name, u.role, u.status, coalesce(a.id::text, ''), u.created_at
		FROM users u LEFT JOIN accounts a ON a.user_id = u.id WHERE u.id = $1`, userID).
		Scan(&p.ID, &p.Email, &p.DisplayName, &p.Role, &p.Status, &p.AccountID, &p.CreatedAt)
	return p, err
}

// PruneSessions deletes sessions that can no longer be used.
func (s *Service) PruneSessions(ctx context.Context) error {
	_, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE refresh_expires_at < now() - interval '1 day'`)
	return err
}
