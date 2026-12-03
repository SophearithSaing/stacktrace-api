package social

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// TestCreatePostInvalid checks shared post and reply validation without database access.
func TestCreatePostInvalid(t *testing.T) {
	id := uuid.NewString()
	for _, tt := range []struct {
		name    string
		payload PostPayload
	}{
		{"empty", PostPayload{}},
		{"blank", PostPayload{Body: " \n\t\u2003"}},
		{"too long", PostPayload{Body: strings.Repeat("界", 10001)}},
		{"null character", PostPayload{Body: "Hello\x00"}},
		{"invalid UTF-8", PostPayload{Body: string([]byte{0xff})}},
		{"invalid mention", PostPayload{Body: "Hello", MentionedAccountIDs: []string{"invalid"}}},
		{"duplicate mention", PostPayload{Body: "Hello", MentionedAccountIDs: []string{id, id}}},
		{"equivalent mention", PostPayload{Body: "Hello", MentionedAccountIDs: []string{id, strings.ToUpper(id)}}},
		{"too many mentions", PostPayload{Body: "Hello", MentionedAccountIDs: make([]string, 21)}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewService(nil).createPost(t.Context(), id, tt.payload)
			if !errors.Is(err, ErrInvalidPost) {
				t.Fatalf("error = %v, want invalid post", err)
			}
			_, err = NewService(nil).createReply(t.Context(), id, id, tt.payload)
			if !errors.Is(err, ErrInvalidPost) {
				t.Fatalf("reply error = %v, want invalid post", err)
			}
		})
	}
}

// TestReplyInvalidParent checks that reply writes and reads reject malformed parent IDs.
func TestReplyInvalidParent(t *testing.T) {
	service := NewService(nil)
	_, err := service.createReply(t.Context(), uuid.NewString(), "invalid", PostPayload{Body: "Hello"})
	if !errors.Is(err, ErrInvalidPost) {
		t.Fatalf("create error = %v, want invalid post", err)
	}
	_, err = service.listReplies(t.Context(), "invalid", "", "")
	if !errors.Is(err, ErrInvalidPost) {
		t.Fatalf("list error = %v, want invalid post", err)
	}
}

// TestGetPostInvalidID checks that malformed IDs are rejected before database access.
func TestGetPostInvalidID(t *testing.T) {
	if _, err := NewService(nil).getPost(t.Context(), "invalid"); !errors.Is(err, ErrInvalidPost) {
		t.Fatalf("error = %v, want invalid post", err)
	}
}
