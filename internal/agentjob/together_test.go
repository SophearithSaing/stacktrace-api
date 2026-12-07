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

// TestTogetherGenerate checks the structured output request and completion extraction.
func TestTogetherGenerate(t *testing.T) {
	const maxTokens = 32768
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("unexpected provider request: %s %s", r.Method, r.URL.Path)
		}
		var request togetherRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		if request.Model != "test-model" || request.MaxTokens != maxTokens ||
			request.ResponseFormat.Type != "json_schema" ||
			!request.ResponseFormat.JSONSchema.Strict || !json.Valid(request.ResponseFormat.JSONSchema.Schema) ||
			len(request.Messages) != 2 {
			t.Errorf("unexpected chat request: %+v", request)
			return
		}
		var input GenerationRequest
		if err := json.Unmarshal([]byte(request.Messages[1].Content), &input); err != nil ||
			input.Action != CreateReply || input.SourceBody == nil || *input.SourceBody != "source context" {
			t.Errorf("unexpected generation context: %+v error=%v", input, err)
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"body\":\"Generated\"}"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()
	client := NewTogetherClient("test-key", "test-model", maxTokens)
	client.endpoint = server.URL + "/v1/chat/completions"
	source := "source context"
	raw, err := client.Generate(t.Context(), GenerationRequest{Action: CreateReply, SourceBody: &source})
	if err != nil || string(raw) != `{"body":"Generated"}` {
		t.Fatalf("generated payload = %q, error = %v", raw, err)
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
