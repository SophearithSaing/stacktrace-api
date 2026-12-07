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
			_, err := NewService(nil, nil).createPost(t.Context(), id, tt.payload)
			if !errors.Is(err, ErrInvalidPost) {
				t.Fatalf("error = %v, want invalid post", err)
			}
			_, err = NewService(nil, nil).createReply(t.Context(), id, id, tt.payload)
			if !errors.Is(err, ErrInvalidPost) {
				t.Fatalf("reply error = %v, want invalid post", err)
			}
		})
	}
}

// TestReplyInvalidParent checks that reply writes and reads reject malformed parent IDs.
func TestReplyInvalidParent(t *testing.T) {
	service := NewService(nil, nil)
	_, err := service.createReply(t.Context(), uuid.NewString(), "invalid", PostPayload{Body: "Hello"})
	if !errors.Is(err, ErrInvalidPost) {
		t.Fatalf("create error = %v, want invalid post", err)
	}
	_, err = service.listReplies(t.Context(), uuid.NewString(), "invalid", "", "")
	if !errors.Is(err, ErrInvalidPost) {
		t.Fatalf("list error = %v, want invalid post", err)
	}
}

// TestGetPostInvalidID checks that malformed IDs are rejected before database access.
func TestGetPostInvalidID(t *testing.T) {
	if _, err := NewService(nil, nil).getPost(t.Context(), uuid.NewString(), "invalid"); !errors.Is(err, ErrInvalidPost) {
		t.Fatalf("error = %v, want invalid post", err)
	}
}

// TestReactionValidation checks reaction names and rejects invalid input before database access.
func TestReactionValidation(t *testing.T) {
	id := uuid.NewString()
	for _, reactionType := range []string{"like", "Like", "laugh", "👍", strings.Repeat("界", 32)} {
		canonical, err := validateReaction(strings.ToUpper(id), reactionType)
		if err != nil || canonical != id {
			t.Errorf("valid reaction %q returned %q, %v", reactionType, canonical, err)
		}
	}
	service := NewService(nil, nil)
	for _, reactionType := range []string{"", " \t\u2003", strings.Repeat("界", 33), "a\x00", string([]byte{0xff})} {
		for _, err := range []error{
			service.addReaction(t.Context(), id, id, reactionType),
			service.removeReaction(t.Context(), id, id, reactionType),
		} {
			if !errors.Is(err, ErrInvalidReaction) {
				t.Errorf("reaction %q returned %v, want invalid reaction", reactionType, err)
			}
		}
	}
	for _, err := range []error{
		service.addReaction(t.Context(), id, "invalid", "like"),
		service.removeReaction(t.Context(), id, "invalid", "like"),
	} {
		if !errors.Is(err, ErrInvalidPost) {
			t.Errorf("invalid post ID returned %v", err)
		}
	}
}
