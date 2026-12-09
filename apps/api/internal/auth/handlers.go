package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"matchpoint/apps/api/internal/httpx"
)

const (
	refreshCookie = "mp_refresh"
	cookiePath    = "/api/v1/auth"
	// A browser will not send this header cross-site without a CORS preflight,
	// which this API does not approve; it protects the cookie endpoints.
	csrfHeader = "X-Requested-With"
	csrfValue  = "matchpoint"
)

// Auditor records security relevant actions.
type Auditor interface {
	Record(r *http.Request, userID, action string, detail map[string]any)
}

// Handlers exposes the service over HTTP.
type Handlers struct {
	Service      *Service
	Audit        Auditor
	CookieSecure bool
	// OnRegister opens the engine side of a new account. A failure is not fatal:
	// the account is opened on first use instead.
	OnRegister func(ctx context.Context, accountID string) error
}

type RegisterRequest struct {
	Email       string `json:"email"`
	DisplayName string `json:"displayName"`
	Password    string `json:"password"`
}

type LoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// SessionResponse carries the short lived access token. The refresh token is
// only ever sent as an HttpOnly cookie.
type SessionResponse struct {
	User                 Profile   `json:"user"`
	AccessToken          string    `json:"accessToken"`
	AccessTokenExpiresAt time.Time `json:"accessTokenExpiresAt"`
}

func (h *Handlers) setCookie(w http.ResponseWriter, value string, expires time.Time) {
	cookie := &http.Cookie{
		Name:     refreshCookie,
		Value:    value,
		Path:     cookiePath,
		HttpOnly: true,
		Secure:   h.CookieSecure,
		SameSite: http.SameSiteStrictMode,
		Expires:  expires,
	}
	if value == "" {
		cookie.MaxAge = -1
	}
	http.SetCookie(w, cookie)
}

func (h *Handlers) start(w http.ResponseWriter, status int, profile Profile, tokens Tokens) {
	h.setCookie(w, tokens.Refresh, tokens.RefreshExpires)
	httpx.JSON(w, status, SessionResponse{User: profile, AccessToken: tokens.Access, AccessTokenExpiresAt: tokens.AccessExpiresAt})
}

func (h *Handlers) register(w http.ResponseWriter, r *http.Request) error {
	var body RegisterRequest
	if err := httpx.Decode(w, r, &body); err != nil {
		return err
	}
	profile, err := h.Service.Register(r.Context(), body.Email, body.DisplayName, body.Password, "user")
	if err != nil {
		return err
	}
	h.Audit.Record(r, profile.ID, "auth.register", nil)
	if err := h.OnRegister(r.Context(), profile.AccountID); err != nil {
		slog.Warn("account will be opened on first use", "account_id", profile.AccountID, "error", err)
	}
	_, tokens, err := h.Service.Login(r.Context(), body.Email, body.Password, r.UserAgent())
	if err != nil {
		return err
	}
	h.start(w, http.StatusCreated, profile, tokens)
	return nil
}

func (h *Handlers) login(w http.ResponseWriter, r *http.Request) error {
	var body LoginRequest
	if err := httpx.Decode(w, r, &body); err != nil {
		return err
	}
	profile, tokens, err := h.Service.Login(r.Context(), body.Email, body.Password, r.UserAgent())
	if err != nil {
		if errors.Is(err, httpx.ErrInvalidCredentials) {
			h.Audit.Record(r, "", "auth.login_failed", nil)
		}
		return err
	}
	h.Audit.Record(r, profile.ID, "auth.login", nil)
	h.start(w, http.StatusOK, profile, tokens)
	return nil
}

func requireCSRFHeader(r *http.Request) error {
	if r.Header.Get(csrfHeader) != csrfValue {
		return httpx.ErrForbidden.Msg("missing %s header", csrfHeader)
	}
	return nil
}

func (h *Handlers) refresh(w http.ResponseWriter, r *http.Request) error {
	if err := requireCSRFHeader(r); err != nil {
		return err
	}
	cookie, err := r.Cookie(refreshCookie)
	if err != nil {
		return httpx.ErrUnauthenticated
	}
	profile, tokens, err := h.Service.Refresh(r.Context(), cookie.Value, r.UserAgent())
	if err != nil {
		if errors.Is(err, ErrReused) {
			h.Audit.Record(r, profile.ID, "auth.refresh_reuse", nil)
			h.setCookie(w, "", time.Unix(0, 0))
		}
		return err
	}
	h.start(w, http.StatusOK, profile, tokens)
	return nil
}

func (h *Handlers) logout(w http.ResponseWriter, r *http.Request) error {
	if err := requireCSRFHeader(r); err != nil {
		return err
	}
	refresh := ""
	if cookie, err := r.Cookie(refreshCookie); err == nil {
		refresh = cookie.Value
	}
	access := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if err := h.Service.Logout(r.Context(), refresh, access); err != nil {
		return err
	}
	h.setCookie(w, "", time.Unix(0, 0))
	h.Audit.Record(r, "", "auth.logout", nil)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *Handlers) me(w http.ResponseWriter, r *http.Request) error {
	profile, err := h.Service.Profile(r.Context(), httpx.Caller(r.Context()).UserID)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, profile)
	return nil
}

// Routes lists the authentication endpoints.
func (h *Handlers) Routes() []httpx.Route {
	return []httpx.Route{
		{Method: "POST", Path: "/api/v1/auth/register", Tag: "auth", Summary: "Create a user and a simulated trading account",
			Description: "Passwords need 10 to 128 characters. The new account receives simulated cash and units.",
			Limit:       httpx.LimitAuth, Request: RegisterRequest{}, Response: SessionResponse{}, Status: http.StatusCreated,
			Errors: []*httpx.Error{httpx.ErrInvalidRequest, httpx.ErrEmailTaken}, Handler: h.register},
		{Method: "POST", Path: "/api/v1/auth/login", Tag: "auth", Summary: "Sign in",
			Limit: httpx.LimitAuth, Request: LoginRequest{}, Response: SessionResponse{}, Status: http.StatusOK,
			Errors: []*httpx.Error{httpx.ErrInvalidCredentials}, Handler: h.login},
		{Method: "POST", Path: "/api/v1/auth/refresh", Tag: "auth", Summary: "Rotate the refresh token and get a new access token",
			Description: "Uses the refresh cookie and requires the header X-Requested-With: matchpoint.",
			Limit:       httpx.LimitAPI, Response: SessionResponse{}, Status: http.StatusOK,
			Errors: []*httpx.Error{httpx.ErrUnauthenticated, httpx.ErrForbidden}, Handler: h.refresh},
		{Method: "POST", Path: "/api/v1/auth/logout", Tag: "auth", Summary: "Revoke the session",
			Description: "Requires the header X-Requested-With: matchpoint.",
			Limit:       httpx.LimitAPI, Status: http.StatusNoContent,
			Errors: []*httpx.Error{httpx.ErrForbidden}, Handler: h.logout},
		{Method: "GET", Path: "/api/v1/auth/me", Tag: "auth", Summary: "The signed-in user",
			Access: httpx.User, Response: Profile{}, Status: http.StatusOK, Handler: h.me},
	}
}
