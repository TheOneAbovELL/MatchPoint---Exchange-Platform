// Package middleware wraps route handlers with the cross-cutting rules:
// correlation id, panic recovery, logging, authentication, authorisation and
// rate limiting.
package middleware

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"matchpoint/apps/api/internal/httpx"
	"matchpoint/apps/api/internal/ids"
	"matchpoint/apps/api/internal/metrics"
	"matchpoint/apps/api/internal/ratelimit"
)

// Budgets are requests allowed per window.
type Budgets struct {
	Auth   int // per client address per minute
	Orders int // per user per minute
	API    int // per client address per minute
}

// Chain builds handlers.
type Chain struct {
	Authenticate func(ctx context.Context, token string) (httpx.Principal, time.Time, error)
	Limiter      *ratelimit.Limiter
	Budgets      Budgets
	Metrics      *metrics.Metrics
	// TrustedProxies are hosts or addresses whose X-Real-IP header is believed.
	TrustedProxies []string

	mu       sync.Mutex
	resolved []string
	checked  time.Time
}

func (c *Chain) trusted(address string) bool {
	if len(c.TrustedProxies) == 0 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.checked) > 30*time.Second {
		var all []string
		for _, host := range c.TrustedProxies {
			if net.ParseIP(host) != nil {
				all = append(all, host)
				continue
			}
			if found, err := net.LookupHost(host); err == nil {
				all = append(all, found...)
			}
		}
		c.resolved, c.checked = all, time.Now()
	}
	return slices.Contains(c.resolved, address)
}

// ClientAddress is the caller's address, looking through a trusted proxy only.
func (c *Chain) ClientAddress(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if real := r.Header.Get("X-Real-IP"); real != "" && net.ParseIP(real) != nil && c.trusted(host) {
		return real
	}
	return host
}

type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// Hijack lets the WebSocket upgrade pass through.
func (r *recorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("hijacking is not supported")
	}
	r.status = http.StatusSwitchingProtocols
	return hijacker.Hijack()
}

func requestID(r *http.Request) string {
	id := r.Header.Get("X-Request-ID")
	if len(id) < 8 || len(id) > 64 || strings.IndexFunc(id, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-')
	}) >= 0 {
		return ids.UUID()
	}
	return id
}

// Observe adds the correlation id, security headers, panic recovery, logging
// and metrics. name is the route pattern, so labels stay low cardinality.
func (c *Chain) Observe(name string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		id := requestID(r)
		header := w.Header()
		header.Set("X-Request-ID", id)
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("X-Frame-Options", "DENY")
		header.Set("Referrer-Policy", "no-referrer")
		if header.Get("Content-Security-Policy") == "" {
			header.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		}
		rec := &recorder{ResponseWriter: w, status: http.StatusOK}
		r = r.WithContext(httpx.WithRequestID(r.Context(), id))
		defer func() {
			if p := recover(); p != nil {
				slog.Error("panic", "request_id", id, "route", name, "panic", p, "stack", string(debug.Stack()))
				writeError(rec, r, httpx.ErrInternal)
			}
			elapsed := time.Since(start)
			c.Metrics.HTTP(name, r.Method, rec.status, elapsed)
			level := slog.LevelInfo
			if rec.status >= 500 {
				level = slog.LevelError
			}
			slog.Log(r.Context(), level, "request", "request_id", id, "method", r.Method, "route", name,
				"status", rec.status, "duration_ms", float64(elapsed.Microseconds())/1000)
		}()
		next.ServeHTTP(rec, r)
	})
}

// ErrorBody is the error envelope.
type ErrorBody struct {
	Error     *httpx.Error `json:"error"`
	RequestID string       `json:"requestId"`
}

func writeError(w http.ResponseWriter, r *http.Request, err *httpx.Error) {
	if err.Status == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", "60")
	}
	httpx.JSON(w, err.Status, ErrorBody{Error: err, RequestID: httpx.RequestID(r.Context())})
}

// WriteError renders any error without leaking internal detail.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	shown, known := httpx.AsError(err)
	if !known {
		slog.Error("unhandled error", "request_id", httpx.RequestID(r.Context()), "error", err)
		// A dependency being away is worth retrying; a bug is not.
		if isOutage(err) {
			shown = httpx.ErrUnavailable
		}
	}
	writeError(w, r, shown)
}

func isOutage(err error) bool {
	var network net.Error
	var connect *pgconn.ConnectError
	var server *pgconn.PgError
	return errors.As(err, &network) || errors.As(err, &connect) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, context.DeadlineExceeded) || pgconn.Timeout(err) ||
		// 57P0x: the database is shutting down or starting up.
		(errors.As(err, &server) && strings.HasPrefix(server.Code, "57P"))
}

// Route applies a route's access and rate rules around its handler.
func (c *Chain) Route(route httpx.Route) http.Handler {
	return c.Observe(route.Path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		address := c.ClientAddress(r)
		class, budget := "api", c.Budgets.API
		if route.Limit == httpx.LimitAuth {
			class, budget = "auth", c.Budgets.Auth
		}
		if !c.Limiter.Allow(r.Context(), class+":"+address, budget, time.Minute) {
			WriteError(w, r, httpx.ErrRateLimited)
			return
		}
		if route.Access != httpx.Public {
			token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !found {
				WriteError(w, r, httpx.ErrUnauthenticated)
				return
			}
			principal, _, err := c.Authenticate(r.Context(), token)
			if err != nil {
				WriteError(w, r, err)
				return
			}
			if route.Access == httpx.Admin && principal.Role != "admin" {
				WriteError(w, r, httpx.ErrForbidden)
				return
			}
			r = r.WithContext(httpx.WithPrincipal(r.Context(), principal))
			if route.Limit == httpx.LimitOrders &&
				!c.Limiter.Allow(r.Context(), "orders:"+principal.UserID, c.Budgets.Orders, time.Minute) {
				WriteError(w, r, httpx.ErrRateLimited)
				return
			}
		}
		if err := route.Handler(w, r); err != nil {
			WriteError(w, r, err)
		}
	}))
}
