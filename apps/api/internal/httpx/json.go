package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
)

// MaxBodyBytes bounds every request body.
const MaxBodyBytes = 16 * 1024

// Decode reads a JSON object into dst, rejecting unknown fields and trailing
// data so that a typo never silently changes the meaning of an order.
func Decode(w http.ResponseWriter, r *http.Request, dst any) error {
	if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != "application/json" {
		return ErrUnsupportedMedia
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		var tooLarge *http.MaxBytesError
		var typeErr *json.UnmarshalTypeError
		switch {
		case errors.As(err, &tooLarge):
			return ErrPayloadTooLarge
		case errors.As(err, &typeErr):
			return ErrInvalidRequest.Msg("field %q has the wrong type", typeErr.Field)
		case strings.HasPrefix(err.Error(), "json: unknown field"):
			return ErrInvalidRequest.Msg("%s", strings.TrimPrefix(err.Error(), "json: "))
		default:
			return ErrInvalidRequest.Msg("the body is not valid JSON")
		}
	}
	if _, err := decoder.Token(); err != io.EOF {
		return ErrInvalidRequest.Msg("the body must contain a single JSON object")
	}
	return nil
}

// JSON writes a response.
func JSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if body != nil {
		_ = json.NewEncoder(w).Encode(body)
	}
}

// Page is the cursor pagination accepted by list endpoints: newest first,
// strictly older than Before.
type Page struct {
	Limit  int
	Before int64 // 0 means from the newest
}

const (
	defaultLimit = 50
	maxLimit     = 200
)

// ParsePage reads ?limit= and ?before=.
func ParsePage(r *http.Request) (Page, error) {
	page := Page{Limit: defaultLimit}
	query := r.URL.Query()
	if raw := query.Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > maxLimit {
			return page, ErrInvalidRequest.Msg("limit must be between 1 and %d", maxLimit)
		}
		page.Limit = limit
	}
	if raw := query.Get("before"); raw != "" {
		before, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || before < 1 {
			return page, ErrInvalidRequest.Msg("before must be a positive cursor")
		}
		page.Before = before
	}
	return page, nil
}

// List is the envelope of every paginated response.
type List[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"nextCursor,omitempty"`
	Meta       Meta   `json:"meta"`
}

// Meta says where data came from. "engine" is authoritative; "projection" may
// lag, and is complete up to AsOfSequence.
type Meta struct {
	Source       string `json:"source" enum:"engine,projection"`
	AsOfSequence uint64 `json:"asOfSequence"`
}

// NewList trims the extra row that was fetched to detect a further page.
func NewList[T any](rows []T, page Page, cursor func(T) int64, meta Meta) List[T] {
	list := List[T]{Items: rows, Meta: meta}
	if len(rows) > page.Limit {
		list.Items = rows[:page.Limit]
		list.NextCursor = strconv.FormatInt(cursor(list.Items[page.Limit-1]), 10)
	}
	if list.Items == nil {
		list.Items = []T{}
	}
	return list
}
