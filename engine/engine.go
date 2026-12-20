// Package engine is the seam between the provider link and a local
// inference server.
package engine

import (
	"context"
	"fmt"
)

// Usage is the token accounting of one finished chat completion.
type Usage struct{ PromptTokens, CompletionTokens int }

// ModelInfo describes one model the engine serves.
type ModelInfo struct{ ID string }

// Error is returned by Chat (and Models) for upstream failures. Status is the
// HTTP-style status to report (499 for a cancelled call) and FailureCode is
// one of the wire failure codes such as "capacity" or "generation_failure".
type Error struct {
	Status      int
	FailureCode string
	Message     string
}

// Error formats the failure code, status and message.
func (e *Error) Error() string {
	return fmt.Sprintf("engine: %s (status %d): %s", e.FailureCode, e.Status, e.Message)
}

// Engine runs inference against a local server.
type Engine interface {
	Models(ctx context.Context) ([]ModelInfo, error)
	// Chat runs one chat completion. body is OpenAI chat-completions JSON.
	// emit is called once per upstream SSE data event, in order, with the
	// event's JSON payload (no "data: " prefix, no trailing newlines). The
	// "[DONE]" sentinel is never emitted. If emit returns an error, Chat
	// stops and returns it. Cancelling ctx stops the upstream call.
	Chat(ctx context.Context, body []byte, emit func(event []byte) error) (Usage, error)
}
