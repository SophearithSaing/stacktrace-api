package social

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// ErrInvalidPost indicates invalid post content or identifiers.
var ErrInvalidPost = errors.New("invalid post")

// Service manages social interactions.
type Service struct {
	repo *Repository
}

// NewService creates a social service with its repository.
func NewService(repo *Repository) *Service {
	return &Service{repo: repo}
}

// createPost validates content without changing its formatting.
func (s *Service) createPost(ctx context.Context, authorID string, payload PostPayload) (Post, error) {
	if !utf8.ValidString(payload.Body) || strings.ContainsRune(payload.Body, '\x00') ||
		strings.TrimSpace(payload.Body) == "" || utf8.RuneCountInString(payload.Body) > 10000 {
		return Post{}, fmt.Errorf("%w: body must contain 1–10000 characters and cannot be blank", ErrInvalidPost)
	}
	if len(payload.MentionedAccountIDs) > 20 {
		return Post{}, fmt.Errorf("%w: at most 20 mentioned accounts are allowed", ErrInvalidPost)
	}
	mentions := make([]string, 0, len(payload.MentionedAccountIDs))
	seen := make(map[uuid.UUID]bool, len(payload.MentionedAccountIDs))
	for _, raw := range payload.MentionedAccountIDs {
		id, err := uuid.Parse(raw)
		if err != nil || seen[id] {
			return Post{}, fmt.Errorf("%w: mentioned account IDs must be valid and unique", ErrInvalidPost)
		}
		seen[id] = true
		mentions = append(mentions, id.String())
	}
	sort.Strings(mentions)
	return s.repo.createRootPost(ctx, authorID, payload.Body, mentions)
}

// getPost returns a post or tombstone using a validated identifier.
func (s *Service) getPost(ctx context.Context, rawID string) (Post, error) {
	id, err := uuid.Parse(rawID)
	if err != nil {
		return Post{}, fmt.Errorf("%w: post ID must be a UUID", ErrInvalidPost)
	}
	return s.repo.findPost(ctx, id.String())
}

// listPosts returns a page without counting the entire feed.
func (s *Service) listPosts(ctx context.Context, rawLimit, rawCursor string) (PostPage, error) {
	limit, cursor, err := parsePostPage(rawLimit, rawCursor)
	if err != nil {
		return PostPage{}, err
	}
	posts, err := s.repo.listRootPosts(ctx, limit+1, cursor)
	if err != nil {
		return PostPage{}, err
	}
	page := PostPage{Items: posts}
	if len(posts) > limit {
		page.Items = posts[:limit]
		next, err := encodePostCursor(page.Items[limit-1])
		if err != nil {
			return PostPage{}, fmt.Errorf("encode post cursor: %w", err)
		}
		page.NextCursor = &next
	}
	return page, nil
}
