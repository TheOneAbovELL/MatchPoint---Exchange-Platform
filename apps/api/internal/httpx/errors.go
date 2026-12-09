// Package httpx holds the HTTP plumbing shared by every handler group.
package httpx

import (
	"errors"
	"fmt"
	"net/http"
)

// Error is the only shape of failure a client ever sees.
type Error struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

// With returns a copy carrying extra details.
func (e *Error) With(details any) *Error {
	c := *e
	c.Details = details
	return &c
}

// Msg returns a copy with a more specific message.
func (e *Error) Msg(format string, args ...any) *Error {
	c := *e
	c.Message = fmt.Sprintf(format, args...)
	return &c
}

func newError(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

// The error catalogue.
var (
	ErrInvalidRequest      = newError(http.StatusBadRequest, "INVALID_REQUEST", "the request is not valid")
	ErrInvalidOrder        = newError(http.StatusUnprocessableEntity, "INVALID_ORDER", "the order is not valid")
	ErrUnauthenticated     = newError(http.StatusUnauthorized, "UNAUTHENTICATED", "sign in to continue")
	ErrInvalidCredentials  = newError(http.StatusUnauthorized, "INVALID_CREDENTIALS", "email or password is incorrect")
	ErrForbidden           = newError(http.StatusForbidden, "FORBIDDEN", "you do not have access to this resource")
	ErrNotFound            = newError(http.StatusNotFound, "NOT_FOUND", "no such resource")
	ErrAccountNotFound     = newError(http.StatusNotFound, "ACCOUNT_NOT_FOUND", "no such account")
	ErrInstrumentNotFound  = newError(http.StatusNotFound, "INSTRUMENT_NOT_FOUND", "no such instrument")
	ErrOrderNotFound       = newError(http.StatusNotFound, "ORDER_NOT_FOUND", "no such order")
	ErrTradeNotFound       = newError(http.StatusNotFound, "TRADE_NOT_FOUND", "no such trade")
	ErrMethodNotAllowed    = newError(http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
	ErrEmailTaken          = newError(http.StatusConflict, "EMAIL_TAKEN", "an account with this email already exists")
	ErrOrderNotCancellable = newError(http.StatusConflict, "ORDER_NOT_CANCELLABLE", "the order can no longer be cancelled")
	ErrDuplicateRequest    = newError(http.StatusConflict, "DUPLICATE_REQUEST", "this idempotency key was used for a different request")
	ErrPayloadTooLarge     = newError(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "the request body is too large")
	ErrUnsupportedMedia    = newError(http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "send application/json")
	ErrRateLimited         = newError(http.StatusTooManyRequests, "RATE_LIMIT_EXCEEDED", "too many requests, slow down")
	ErrInsufficientFunds   = newError(http.StatusUnprocessableEntity, "INSUFFICIENT_FUNDS", "not enough available cash")
	ErrInsufficientStock   = newError(http.StatusUnprocessableEntity, "INSUFFICIENT_INVENTORY", "not enough available units")
	ErrInstrumentHalted    = newError(http.StatusUnprocessableEntity, "INSTRUMENT_HALTED", "trading in this instrument is halted")
	ErrNoLiquidity         = newError(http.StatusUnprocessableEntity, "NO_LIQUIDITY", "there is nothing to trade against")
	ErrNotFillable         = newError(http.StatusUnprocessableEntity, "FOK_NOT_FILLABLE", "the order could not be filled in full")
	ErrDuplicateClientID   = newError(http.StatusConflict, "DUPLICATE_CLIENT_ORDER_ID", "this client order id was already used")
	ErrDepositLimit        = newError(http.StatusUnprocessableEntity, "DEPOSIT_LIMIT", "the deposit is outside the permitted range")
	ErrEngineUnavailable   = newError(http.StatusServiceUnavailable, "ENGINE_UNAVAILABLE", "the matching engine did not confirm the request")
	ErrUnavailable         = newError(http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "the service is temporarily unavailable")
	ErrInternal            = newError(http.StatusInternalServerError, "INTERNAL", "something went wrong")
)

// AsError converts any error into a client-safe one. Unknown errors become
// INTERNAL so that no internal detail leaks.
func AsError(err error) (*Error, bool) {
	var e *Error
	if errors.As(err, &e) {
		return e, true
	}
	return ErrInternal, false
}
