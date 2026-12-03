package social

import (
	"encoding/json"
	"testing"
)

// TestPostJSON checks response fields and nullable content for posts and tombstones.
func TestPostJSON(t *testing.T) {
	body, parent := "Hello", "parent-id"
	for _, tt := range []struct {
		name string
		post Post
	}{
		{"root", Post{ID: "root-id", RootPostID: "root-id", Body: &body, MentionedAccountIDs: []string{}, Reactions: []ReactionSummary{}}},
		{"reply", Post{ID: "reply-id", RootPostID: "root-id", ParentPostID: &parent, Body: &body, MentionedAccountIDs: []string{"mentioned-id"}, Reactions: []ReactionSummary{{ReactionType: "laugh", Count: 2, Reacted: true}}}},
		{"tombstone", Post{ID: "deleted-id", RootPostID: "root-id", MentionedAccountIDs: []string{}, Reactions: []ReactionSummary{}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			data, err := json.Marshal(tt.post)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(data, &fields); err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{
				"id", "root_post_id", "author_id", "parent_post_id", "body",
				"mentioned_account_ids", "reactions", "created_at", "updated_at", "deleted_at", "locked_at",
			} {
				if _, ok := fields[field]; !ok {
					t.Errorf("missing response field %q", field)
				}
			}
			if _, ok := fields["edited_at"]; ok {
				t.Error("response contains obsolete edited_at field")
			}
			if string(fields["updated_at"]) == "null" {
				t.Error("updated_at is null")
			}
			if tt.post.ParentPostID == nil && string(fields["parent_post_id"]) != "null" {
				t.Error("root parent is not null")
			}
			if tt.post.Body == nil && string(fields["body"]) != "null" {
				t.Error("tombstone body is not null")
			}
			if len(tt.post.MentionedAccountIDs) == 0 && string(fields["mentioned_account_ids"]) != "[]" {
				t.Error("empty mentions are not an array")
			}
			if len(tt.post.Reactions) == 0 && string(fields["reactions"]) != "[]" {
				t.Error("empty reactions are not an array")
			}
		})
	}
}
