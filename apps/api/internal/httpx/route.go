package httpx

import (
	"context"
	"net/http"
)

// Access is who may call a route.
type Access int

const (
	Public Access = iota
	User
	Admin
)

// Limit names a rate-limit budget.
type Limit int

const (
	LimitAPI Limit = iota
	LimitAuth
	LimitOrders
)

// Query describes one query parameter for the API documentation.
type Query struct {
	Name        string
	Description string
}

// Route is a handler plus everything the API documentation says about it, so
// the document is generated from what is actually served.
type Route struct {
	Method      string
	Path        string
	Tag         string
	Summary     string
	Description string
	Access      Access
	Limit       Limit
	Query       []Query
	Paginated   bool
	Idempotent  bool // accepts Idempotency-Key
	Request     any  // zero value of the body type, or nil
	Response    any  // zero value of the success body type, or nil
	Status      int  // success status
	Errors      []*Error
	Handler     func(w http.ResponseWriter, r *http.Request) error
}

// Principal is the authenticated caller.
type Principal struct {
	UserID    string
	AccountID string // empty for an administrator without a trading account
	Email     string
	Role      string
	SessionID string
}

type principalKey struct{}
type requestIDKey struct{}

// WithPrincipal stores the caller on the context.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// Caller returns the authenticated principal; routes with Access above Public
// always have one.
func Caller(ctx context.Context) Principal {
	p, _ := ctx.Value(principalKey{}).(Principal)
	return p
}

// WithRequestID stores the correlation id.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

// RequestID returns the correlation id of the request.
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}
