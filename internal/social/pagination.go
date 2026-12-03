package social

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/google/uuid"
)

// ErrInvalidPage indicates invalid pagination parameters.
var ErrInvalidPage = errors.New("invalid pagination parameters")

type postCursor struct {
	CreatedAt time.Time `json:"created_at"`
	ID        string    `json:"id"`
}

// parsePostPage validates the page limit and decodes an optional post cursor.
func parsePostPage(rawLimit, rawCursor string) (int, *postCursor, error) {
	limit := 20
	if rawLimit != "" {
		value, err := strconv.Atoi(rawLimit)
		if err != nil || value < 1 || value > 100 {
			return 0, nil, ErrInvalidPage
		}
		limit = value
	}
	if rawCursor == "" {
		return limit, nil, nil
	}
	if len(rawCursor) > 512 {
		return 0, nil, ErrInvalidPage
	}
	data, err := base64.RawURLEncoding.DecodeString(rawCursor)
	if err != nil {
		return 0, nil, ErrInvalidPage
	}
	var cursor postCursor
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cursor); err != nil {
		return 0, nil, ErrInvalidPage
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		return 0, nil, ErrInvalidPage
	}
	id, err := uuid.Parse(cursor.ID)
	if err != nil || cursor.CreatedAt.IsZero() || cursor.CreatedAt.Year() < 1 || cursor.CreatedAt.Year() > 9999 {
		return 0, nil, ErrInvalidPage
	}
	cursor.ID = id.String()
	return limit, &cursor, nil
}

// encodePostCursor encodes a post's timestamp and ID as an opaque cursor.
func encodePostCursor(post Post) (string, error) {
	data, err := json.Marshal(postCursor{CreatedAt: post.CreatedAt, ID: post.ID})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}

// buildPostPage trims the lookahead item and creates a cursor from the last returned post.
func buildPostPage(posts []Post, limit int) (PostPage, error) {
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
