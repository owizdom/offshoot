package localapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/owizdom/offshoot/engine"
)

var jsonUnmarshal = json.Unmarshal

var completionSeq atomic.Uint64

type chunk struct {
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
}

func engineFailure(err error) (int, string, string) {
	var ee *engine.Error
	if errors.As(err, &ee) {
		st := ee.Status
		if st < 400 {
			st = http.StatusInternalServerError
		}
		code := ee.FailureCode
		if code == "" {
			code = "generation_failure"
		}
		return st, code, ee.Message
	}
	return http.StatusInternalServerError, "generation_failure", err.Error()
}

func (s *server) serveLocal(w http.ResponseWriter, r *http.Request, body []byte, model string, stream bool) {
	if stream {
		s.localStream(w, r, body)
		return
	}
	var content bytes.Buffer
	var finish *string
	usage, err := s.cfg.Engine.Chat(r.Context(), body, func(ev []byte) error {
		var c chunk
		if json.Unmarshal(ev, &c) != nil || len(c.Choices) == 0 {
			return nil
		}
		content.WriteString(c.Choices[0].Delta.Content)
		if c.Choices[0].FinishReason != nil {
			finish = c.Choices[0].FinishReason
		}
		return nil
	})
	if err != nil {
		st, code, msg := engineFailure(err)
		writeError(w, st, code, msg)
		return
	}
	out := map[string]any{
		"id":      fmt.Sprintf("chatcmpl-offshoot-%d", completionSeq.Add(1)),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   model,
		"choices": []map[string]any{{
			"index":         0,
			"message":       map[string]any{"role": "assistant", "content": content.String()},
			"finish_reason": finish,
		}},
		"usage": map[string]any{
			"prompt_tokens":     usage.PromptTokens,
			"completion_tokens": usage.CompletionTokens,
			"total_tokens":      usage.PromptTokens + usage.CompletionTokens,
		},
	}
	b, _ := json.Marshal(out)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

func (s *server) localStream(w http.ResponseWriter, r *http.Request, body []byte) {
	fl, _ := w.(http.Flusher)
	started := false
	start := func() {
		if started {
			return
		}
		started = true
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
	}
	flush := func() {
		if fl != nil {
			fl.Flush()
		}
	}
	_, err := s.cfg.Engine.Chat(r.Context(), body, func(ev []byte) error {
		start()
		if _, err := w.Write(append(append([]byte("data: "), ev...), '\n', '\n')); err != nil {
			return err
		}
		flush()
		return nil
	})
	if err != nil {
		if !started {
			st, code, msg := engineFailure(err)
			writeError(w, st, code, msg)
		}
		return
	}
	start()
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
	flush()
}
