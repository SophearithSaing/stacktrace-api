// Package social handles posts, replies, mentions, and reactions.
package social

import "time"

// PostPayload contains the content and explicit mentions for a new post or reply.
type PostPayload struct {
	Body                string   `json:"body"`
	MentionedAccountIDs []string `json:"mentioned_account_ids"`
}

// PostPage contains posts or replies and an optional cursor for the next page.
type PostPage struct {
	Items      []Post  `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

// Post represents a root post or reply, including deletion tombstones.
type Post struct {
	ID                  string            `json:"id"`
	RootPostID          string            `json:"root_post_id"`
	AuthorID            string            `json:"author_id"`
	ParentPostID        *string           `json:"parent_post_id"`
	Body                *string           `json:"body"`
	MentionedAccountIDs []string          `json:"mentioned_account_ids"`
	Reactions           []ReactionSummary `json:"reactions"`
	CreatedAt           time.Time         `json:"created_at"`
	UpdatedAt           time.Time         `json:"updated_at"`
	DeletedAt           *time.Time        `json:"deleted_at"`
	LockedAt            *time.Time        `json:"locked_at"`
}

// ReactionSummary contains a reaction count and the current account's participation.
type ReactionSummary struct {
	ReactionType string `json:"reaction_type"`
	Count        int64  `json:"count"`
	Reacted      bool   `json:"reacted"`
}

// Mention identifies an account explicitly tagged in a post.
type Mention struct {
	PostID             string `json:"post_id"`
	MentionedAccountID string `json:"mentioned_account_id"`
}

// Reaction represents one account's reaction type on a post.
type Reaction struct {
	PostID       string    `json:"post_id"`
	AccountID    string    `json:"account_id"`
	ReactionType string    `json:"reaction_type"`
	CreatedAt    time.Time `json:"created_at"`
}
