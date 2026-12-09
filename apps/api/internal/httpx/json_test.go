package httpx

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func decode(contentType, body string) error {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	var dst struct {
		Quantity int64 `json:"quantity"`
	}
	return Decode(httptest.NewRecorder(), r, &dst)
}

func TestDecodeIsStrict(t *testing.T) {
	cases := []struct {
		name, contentType, body string
		want                    *Error
	}{
		{"ok", "application/json; charset=utf-8", `{"quantity":5}`, nil},
		{"form content type", "application/x-www-form-urlencoded", `{"quantity":5}`, ErrUnsupportedMedia},
		{"no content type", "", `{}`, ErrUnsupportedMedia},
		{"unknown field", "application/json", `{"quantity":5,"qty":6}`, ErrInvalidRequest},
		{"fraction", "application/json", `{"quantity":1.5}`, ErrInvalidRequest},
		{"string number", "application/json", `{"quantity":"5"}`, ErrInvalidRequest},
		{"overflow", "application/json", `{"quantity":99999999999999999999}`, ErrInvalidRequest},
		{"two objects", "application/json", `{"quantity":5}{"quantity":6}`, ErrInvalidRequest},
		{"truncated", "application/json", `{"quantity":`, ErrInvalidRequest},
		{"too large", "application/json", `{"quantity":` + strings.Repeat(" ", MaxBodyBytes) + `1}`, ErrPayloadTooLarge},
	}
	for _, c := range cases {
		err := decode(c.contentType, c.body)
		if c.want == nil {
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			continue
		}
		var got *Error
		if !errors.As(err, &got) || got.Code != c.want.Code {
			t.Errorf("%s: got %v, want %s", c.name, err, c.want.Code)
		}
	}
}

func TestPagination(t *testing.T) {
	page := func(query string) (Page, error) {
		return ParsePage(httptest.NewRequest(http.MethodGet, "/?"+query, nil))
	}
	if p, err := page(""); err != nil || p.Limit != 50 || p.Before != 0 {
		t.Fatalf("defaults: %+v %v", p, err)
	}
	for _, bad := range []string{"limit=0", "limit=201", "limit=x", "before=-1", "before=abc"} {
		if _, err := page(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	list := NewList([]int{9, 8, 7}, Page{Limit: 2}, func(v int) int64 { return int64(v) }, Meta{})
	if len(list.Items) != 2 || list.NextCursor != "8" {
		t.Fatalf("%+v", list)
	}
	last := NewList[int](nil, Page{Limit: 2}, nil, Meta{})
	if last.Items == nil || last.NextCursor != "" {
		t.Fatalf("an empty page must be [] with no cursor: %+v", last)
	}
}

func TestUnknownErrorsAreNotDisclosed(t *testing.T) {
	shown, known := AsError(errors.New("pq: password authentication failed for user admin"))
	if known || shown.Code != "INTERNAL" || strings.Contains(shown.Message, "password") {
		t.Fatalf("%+v", shown)
	}
}
