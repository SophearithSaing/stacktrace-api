package social

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestPostPagination checks defaults and cursor round-tripping.
func TestPostPagination(t *testing.T) {
	post := Post{ID: uuid.NewString(), CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 123456000, time.UTC)}
	raw, err := encodePostCursor(post)
	if err != nil {
		t.Fatal(err)
	}
	limit, cursor, err := parsePostPage("100", raw)
	if err != nil || limit != 100 || cursor.ID != post.ID || !cursor.CreatedAt.Equal(post.CreatedAt) {
		t.Fatalf("cursor did not round-trip: limit=%d cursor=%+v err=%v", limit, cursor, err)
	}
	limit, cursor, err = parsePostPage("", "")
	if err != nil || limit != 20 || cursor != nil {
		t.Fatalf("unexpected defaults: limit=%d cursor=%+v err=%v", limit, cursor, err)
	}
}

// TestPostPaginationInvalid checks invalid limits and malformed cursors.
func TestPostPaginationInvalid(t *testing.T) {
	encoded := func(value string) string {
		return base64.RawURLEncoding.EncodeToString([]byte(value))
	}
	for _, tt := range []struct {
		name   string
		limit  string
		cursor string
	}{
		{name: "zero limit", limit: "0"},
		{name: "negative limit", limit: "-1"},
		{name: "large limit", limit: "101"},
		{name: "non-integer limit", limit: "1.5"},
		{name: "overflow limit", limit: strings.Repeat("9", 100)},
		{name: "invalid encoding", cursor: "!!!"},
		{name: "large cursor", cursor: strings.Repeat("a", 513)},
		{name: "invalid JSON", cursor: encoded("{")},
		{name: "null cursor", cursor: encoded("null")},
		{name: "missing time", cursor: encoded(`{"id":"` + uuid.NewString() + `"}`)},
		{name: "invalid ID", cursor: encoded(`{"created_at":"2026-01-01T00:00:00Z","id":"bad"}`)},
		{name: "out of range time", cursor: encoded(`{"created_at":"0000-01-01T00:00:00Z","id":"` + uuid.NewString() + `"}`)},
		{name: "unknown field", cursor: encoded(`{"extra":true}`)},
		{name: "multiple JSON values", cursor: encoded(`{} {}`)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := parsePostPage(tt.limit, tt.cursor)
			if !errors.Is(err, ErrInvalidPage) {
				t.Fatalf("error = %v, want invalid pagination", err)
			}
		})
	}
}
