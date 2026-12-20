package link

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/owizdom/offshoot/engine"
	"github.com/owizdom/offshoot/seal"
	"github.com/owizdom/offshoot/wire"
)

func (s *session) startJob(req wire.InferenceRequest) {
	jctx, cancel := context.WithCancel(s.ctx)
	j := &job{cancel: cancel}
	s.jmu.Lock()
	if _, dup := s.jobs[req.RequestID]; dup {
		s.jmu.Unlock()
		cancel()
		return
	}
	s.jobs[req.RequestID] = j
	s.jmu.Unlock()

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			s.jmu.Lock()
			delete(s.jobs, req.RequestID)
			s.jmu.Unlock()
			cancel()
		}()
		s.runJob(jctx, req, j)
	}()
}

func (s *session) fail(id string, status int, code, msg string) {
	_ = s.send(&wire.InferenceError{RequestID: id, Error: msg, StatusCode: status, FailureCode: code})
}

func (s *session) runJob(ctx context.Context, req wire.InferenceRequest, j *job) {
	id := req.RequestID
	body, err := seal.Open(s.cfg.Keys, req.EncryptedBody)
	if err != nil {
		s.fail(id, 400, "encryption_failure", "request body could not be opened")
		return
	}
	var probe struct {
		Model string `json:"model"`
	}
	model := ""
	if json.Unmarshal(body, &probe) == nil && probe.Model != "" {
		for _, m := range s.cfg.Models {
			if m.ID == probe.Model {
				model = probe.Model
				break
			}
		}
	}
	// The model and the opened flag become visible together, so a heartbeat
	// never reports "serving" while the job's model slot still says idle.
	s.jmu.Lock()
	j.model = model
	j.opened = true
	s.jmu.Unlock()
	if err := s.send(&wire.InferenceAccepted{RequestID: id}); err != nil {
		return
	}
	emit := func(ev []byte) error {
		sealed, err := seal.SealChunk(s.cfg.Keys, req.EncryptedBody.EphemeralPublicKey,
			[]byte("data: "+string(ev)+"\n\n"))
		if err != nil {
			return err
		}
		return s.send(&wire.InferenceResponseChunk{RequestID: id, EncryptedData: sealed})
	}
	usage, err := s.cfg.Engine.Chat(ctx, body, emit)

	s.jmu.Lock()
	cancelled := j.cancelled
	s.jmu.Unlock()
	var ee *engine.Error
	switch {
	case cancelled:
		s.fail(id, 499, "cancelled", "request cancelled")
	case err == nil:
		_ = s.send(&wire.InferenceComplete{RequestID: id,
			Usage: wire.Usage{PromptTokens: usage.PromptTokens, CompletionTokens: usage.CompletionTokens}})
	case errors.As(err, &ee):
		s.fail(id, ee.Status, ee.FailureCode, ee.Message)
	default:
		s.fail(id, 500, "generation_failure", err.Error())
	}
}
