package social

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ErrInvalidPost indicates invalid post content or identifiers.
var ErrInvalidPost = errors.New("invalid post")

// ErrInvalidReaction indicates an invalid reaction type.
var ErrInvalidReaction = errors.New("reaction type must contain 1–32 characters and cannot be blank")

// Service manages social interactions.
type Service struct {
	repo          *Repository
	onPostCreated func(context.Context, pgx.Tx, Post, PostTriggerContext) error
}

// PostTriggerContext identifies the automated exchange that led to a post.
type PostTriggerContext struct {
	ExchangeID *string
	Depth      int
}

// NewService creates a social service with an optional in-transaction post callback.
func NewService(
	repo *Repository,
	onPostCreated func(context.Context, pgx.Tx, Post, PostTriggerContext) error,
) *Service {
	return &Service{repo: repo, onPostCreated: onPostCreated}
}

// createPost validates content without changing its formatting.
func (s *Service) createPost(ctx context.Context, authorID string, payload PostPayload) (Post, error) {
	payload, err := ValidatePostPayload(payload)
	if err != nil {
		return Post{}, err
	}
	return s.createAccountPost(ctx, authorID, nil, payload)
}

// createReply validates the parent identifier and content before storing a reply.
func (s *Service) createReply(ctx context.Context, authorID, rawParentID string, payload PostPayload) (Post, error) {
	parentID, err := uuid.Parse(rawParentID)
	if err != nil {
		return Post{}, fmt.Errorf("%w: parent post ID must be a UUID", ErrInvalidPost)
	}
	payload, err = ValidatePostPayload(payload)
	if err != nil {
		return Post{}, err
	}
	id := parentID.String()
	return s.createAccountPost(ctx, authorID, &id, payload)
}

// createAccountPost stores the post and any resulting work in one transaction.
func (s *Service) createAccountPost(ctx context.Context, authorID string, parentID *string, payload PostPayload) (Post, error) {
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return Post{}, fmt.Errorf("begin post creation: %w", err)
	}
	defer tx.Rollback(ctx)
	post, err := s.writePost(ctx, tx, &authorID, nil, parentID, payload, PostTriggerContext{})
	if err != nil {
		return Post{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Post{}, fmt.Errorf("commit post creation: %w", err)
	}
	return post, nil
}

// CreateAgentPost validates and writes an agent post or reply in the caller's transaction.
func (s *Service) CreateAgentPost(
	ctx context.Context,
	tx pgx.Tx,
	agentID string,
	parentID *string,
	payload PostPayload,
	trigger PostTriggerContext,
) (Post, error) {
	payload, err := ValidatePostPayload(payload)
	if err != nil {
		return Post{}, err
	}
	return s.writePost(ctx, tx, nil, &agentID, parentID, payload, trigger)
}

// writePost stores a post and invokes the callback before the transaction commits.
func (s *Service) writePost(
	ctx context.Context,
	tx pgx.Tx,
	accountID, agentID, parentID *string,
	payload PostPayload,
	trigger PostTriggerContext,
) (Post, error) {
	post, err := createPostInTx(ctx, tx, accountID, agentID, parentID, payload)
	if err != nil {
		return Post{}, err
	}
	if s.onPostCreated != nil {
		if err := s.onPostCreated(ctx, tx, post, trigger); err != nil {
			return Post{}, fmt.Errorf("handle post creation: %w", err)
		}
	}
	return post, nil
}

// ValidatePostPayload validates content and sorts both mention sets.
func ValidatePostPayload(payload PostPayload) (PostPayload, error) {
	if !utf8.ValidString(payload.Body) || strings.ContainsRune(payload.Body, '\x00') ||
		strings.TrimSpace(payload.Body) == "" || utf8.RuneCountInString(payload.Body) > 10000 {
		return PostPayload{}, fmt.Errorf("%w: body must contain 1–10000 characters and cannot be blank", ErrInvalidPost)
	}
	if len(payload.MentionedAccountIDs)+len(payload.MentionedAgentIDs) > 20 {
		return PostPayload{}, fmt.Errorf("%w: at most 20 mentions are allowed", ErrInvalidPost)
	}
	var err error
	payload.MentionedAccountIDs, err = normalizeMentions(payload.MentionedAccountIDs, "account")
	if err != nil {
		return PostPayload{}, err
	}
	payload.MentionedAgentIDs, err = normalizeMentions(payload.MentionedAgentIDs, "agent")
	return payload, err
}

// normalizeMentions returns sorted, canonical UUIDs with no duplicates.
func normalizeMentions(ids []string, kind string) ([]string, error) {
	mentions := make([]string, 0, len(ids))
	seen := make(map[uuid.UUID]bool, len(ids))
	for _, raw := range ids {
		id, err := uuid.Parse(raw)
		if err != nil || seen[id] {
			return nil, fmt.Errorf("%w: mentioned %s IDs must be valid and unique", ErrInvalidPost, kind)
		}
		seen[id] = true
		mentions = append(mentions, id.String())
	}
	sort.Strings(mentions)
	return mentions, nil
}

// getPost returns a post or tombstone using a validated identifier.
func (s *Service) getPost(ctx context.Context, viewerID, rawID string) (Post, error) {
	id, err := uuid.Parse(rawID)
	if err != nil {
		return Post{}, fmt.Errorf("%w: post ID must be a UUID", ErrInvalidPost)
	}
	return s.repo.findPost(ctx, viewerID, id.String())
}

// listPosts returns a page without counting the entire feed.
func (s *Service) listPosts(ctx context.Context, viewerID, rawLimit, rawCursor string) (PostPage, error) {
	limit, cursor, err := parsePostPage(rawLimit, rawCursor)
	if err != nil {
		return PostPage{}, err
	}
	posts, err := s.repo.listRootPosts(ctx, viewerID, limit+1, cursor)
	if err != nil {
		return PostPage{}, err
	}
	return buildPostPage(posts, limit)
}

// listReplies returns a page of direct replies to a validated parent.
func (s *Service) listReplies(ctx context.Context, viewerID, rawParentID, rawLimit, rawCursor string) (PostPage, error) {
	parentID, err := uuid.Parse(rawParentID)
	if err != nil {
		return PostPage{}, fmt.Errorf("%w: parent post ID must be a UUID", ErrInvalidPost)
	}
	limit, cursor, err := parsePostPage(rawLimit, rawCursor)
	if err != nil {
		return PostPage{}, err
	}
	posts, err := s.repo.listReplies(ctx, viewerID, parentID.String(), limit+1, cursor)
	if err != nil {
		return PostPage{}, err
	}
	return buildPostPage(posts, limit)
}

// listReactionParticipants validates the post ID and any reaction type filter.
func (s *Service) listReactionParticipants(ctx context.Context, rawPostID string, reactionType *string) ([]reactionParticipant, error) {
	postID, err := uuid.Parse(rawPostID)
	if err != nil {
		return nil, fmt.Errorf("%w: post ID must be a UUID", ErrInvalidPost)
	}
	if reactionType != nil {
		if err := ValidateReactionType(*reactionType); err != nil {
			return nil, err
		}
	}
	return s.repo.listReactionParticipants(ctx, postID.String(), reactionType)
}

// addReaction validates the target and type before ensuring the account's reaction exists.
func (s *Service) addReaction(ctx context.Context, accountID, rawPostID, reactionType string) error {
	postID, err := validateReaction(rawPostID, reactionType)
	if err != nil {
		return err
	}
	return s.repo.setAccountReaction(ctx, accountID, postID, reactionType, true)
}

// removeReaction validates the target and type before removing the account's reaction.
func (s *Service) removeReaction(ctx context.Context, accountID, rawPostID, reactionType string) error {
	postID, err := validateReaction(rawPostID, reactionType)
	if err != nil {
		return err
	}
	return s.repo.setAccountReaction(ctx, accountID, postID, reactionType, false)
}

// validateReaction validates the reaction name and returns a canonical post ID.
func validateReaction(rawPostID, reactionType string) (string, error) {
	postID, err := uuid.Parse(rawPostID)
	if err != nil {
		return "", fmt.Errorf("%w: post ID must be a UUID", ErrInvalidPost)
	}
	if err := ValidateReactionType(reactionType); err != nil {
		return "", err
	}
	return postID.String(), nil
}

// ValidateReactionType checks the length and format of a reaction type.
func ValidateReactionType(reactionType string) error {
	if !utf8.ValidString(reactionType) || strings.ContainsRune(reactionType, '\x00') ||
		strings.TrimSpace(reactionType) == "" || utf8.RuneCountInString(reactionType) > 32 {
		return ErrInvalidReaction
	}
	return nil
}

// SetAgentReaction validates and updates an agent's reaction in the caller's transaction.
func (s *Service) SetAgentReaction(ctx context.Context, tx pgx.Tx, agentID, postID, reactionType string, add bool) error {
	postID, err := validateReaction(postID, reactionType)
	if err != nil {
		return err
	}
	return setReactionInTx(ctx, tx, nil, &agentID, postID, reactionType, add)
}
