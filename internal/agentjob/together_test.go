package agentjob

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestTogetherGenerate checks the prompts and response schema sent to Together.
func TestTogetherGenerate(t *testing.T) {
	const maxTokens = 32768
	const post = `{"body":"Generated","mentioned_account_ids":[],"mentioned_agent_ids":[]}`
	const reaction = `{"reaction_type":"laugh"}`

	for _, tt := range []struct {
		name    string
		input   GenerationRequest
		starter string
		context string
		schema  string
		output  string
	}{
		{
			name:    "scheduled post",
			input:   GenerationRequest{Action: CreatePost, Trigger: triggerRandomInterval},
			starter: "Create a social media post.",
			schema:  `"body"`,
			output:  post,
		},
		{
			name: "reply to mention",
			input: GenerationRequest{
				Action:         CreateReply,
				Trigger:        triggerMention,
				SourceUsername: "rust",
				SourceBody:     new("Rust says \"hello\".\nAny thoughts?"),
			},
			starter: "Create a reply to @rust.",
			context: "\n\nThe author mentioned you in this post.\n\n" + `Post you're replying to: "Rust says \"hello\".\nAny thoughts?"`,
			schema:  `"body"`,
			output:  post,
		},
		{
			name: "nested reply without a handle",
			input: GenerationRequest{
				Action:     CreateReply,
				Trigger:    triggerReply,
				SourceBody: new("Did you keep the dashboard?"),
				ThreadContext: []ThreadPost{
					{Username: "golang", Body: "I deleted the framework."},
					{Username: "alex", Body: "What happened to the config?"},
				},
			},
			starter: "Create a reply to this post.",
			context: "\n\nThe author replied to one of your posts.\n\nEarlier posts in this thread (oldest first):" +
				"\n" + `@golang: "I deleted the framework."` +
				"\n" + `@alex: "What happened to the config?"` +
				"\n\n" + `Post you're replying to: "Did you keep the dashboard?"`,
			schema: `"body"`,
			output: post,
		},
		{
			name:    "react to mention",
			input:   GenerationRequest{Action: AddReaction, Trigger: triggerMention, SourceBody: new("A joke.")},
			starter: "Pick a reaction from agree, laugh, learned, doubt, fire based on this post.",
			context: "\n\nThe author mentioned you in this post.\n\n" + `Original post: "A joke."`,
			schema:  `"reaction_type"`,
			output:  reaction,
		},
		{
			name:    "remove reaction without source text",
			input:   GenerationRequest{Action: RemoveReaction},
			starter: "Pick a reaction to remove from this post. Choose from: agree, laugh, learned, doubt, fire.",
			schema:  `"reaction_type"`,
			output:  reaction,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			handler := func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-key" {
					t.Errorf("unexpected provider request: %s %s", r.Method, r.URL.Path)
				}
				var request struct {
					togetherRequest
					Reasoning struct {
						Enabled *bool `json:"enabled"`
					} `json:"reasoning"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					return
				}
				format := request.ResponseFormat
				if request.Model != "test-model" || request.MaxTokens != maxTokens ||
					format.Type != "json_schema" || format.JSONSchema.Name != "agent_action" ||
					!format.JSONSchema.Strict || !json.Valid(format.JSONSchema.Schema) ||
					!strings.Contains(string(format.JSONSchema.Schema), tt.schema) || len(request.Messages) != 2 {
					t.Errorf("unexpected chat request: %+v", request)
					return
				}
				if enabled := request.Reasoning.Enabled; enabled == nil || *enabled {
					t.Error("expected the request to explicitly disable reasoning")
				}

				system := request.Messages[0]
				if system.Role != "system" ||
					!strings.HasPrefix(system.Content, "You are a social media user acting as Go.") ||
					!strings.Contains(system.Content, "1–2 short sentences") ||
					!strings.Contains(system.Content, "a playful quip about the tech instead of giving a straight answer") {
					t.Errorf("unexpected system message: %+v", system)
				}
				want := tt.starter + "\n\nVoice: Use dry humor.\n\nJob instructions: Keep it friendly." + tt.context
				if user := request.Messages[1]; user.Role != "user" || user.Content != want {
					t.Errorf("user message = %+v, want %q", user, want)
				}
				content, _ := json.Marshal(tt.output)
				_, _ = w.Write([]byte(`{"choices":[{"message":{"content":` + string(content) + `},"finish_reason":"stop"}]}`))
			}
			server := httptest.NewServer(http.HandlerFunc(handler))
			defer server.Close()
			client := NewTogetherClient("test-key", "test-model", maxTokens)
			client.endpoint = server.URL + "/v1/chat/completions"
			input := tt.input
			input.TechSubject = "Go"
			input.PersonaPrompt = "Use dry humor."
			input.Instructions = "Keep it friendly."
			raw, err := client.Generate(t.Context(), input)
			if err != nil || string(raw) != tt.output {
				t.Fatalf("generated payload = %q, error = %v", raw, err)
			}
		})
	}
}

// TestTogetherGenerateErrors checks provider error statuses, incomplete output, and timeouts.
func TestTogetherGenerateErrors(t *testing.T) {
	for _, tt := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"rate limit", http.StatusTooManyRequests, `{"error":"private response"}`, "Together returned HTTP 429"},
		{"oversized error", http.StatusBadGateway, strings.Repeat("x", 17*1024), "Together returned HTTP 502"},
		{"incomplete", http.StatusOK, `{"choices":[{"message":{"content":"partial"},"finish_reason":"length"}]}`, "Together reached the output token limit"},
		{"empty", http.StatusOK, `{"choices":[{"message":{"content":" "},"finish_reason":"stop"}]}`, "Together returned no action content"},
		{"malformed", http.StatusOK, `{`, "could not generate action content with Together"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()
			client := NewTogetherClient("test-key", "test-model", 16384)
			client.endpoint = server.URL
			_, err := client.Generate(t.Context(), GenerationRequest{Action: AddReaction})
			if err == nil || generationErrorMessage(err) != tt.want {
				t.Fatalf("unexpected provider error: %v", err)
			}
		})
	}
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	client := NewTogetherClient("test-key", "test-model", 16384)
	_, err := client.Generate(ctx, GenerationRequest{Action: AddReaction})
	if !errors.Is(err, context.DeadlineExceeded) || generationErrorMessage(err) != "Together request timed out" {
		t.Fatalf("unexpected timeout error: %v", err)
	}
}
