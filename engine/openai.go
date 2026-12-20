package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

type openAI struct {
	base   string
	client *http.Client
}

// NewOpenAI talks to an OpenAI-compatible server at baseURL (for example
// http://127.0.0.1:8081). It POSTs baseURL + "/v1/chat/completions" with
// stream and stream_options.include_usage forced on and every other key kept
// byte for byte. A nil client means a default client with no overall timeout.
func NewOpenAI(baseURL string, client *http.Client) Engine {
	if client == nil {
		client = &http.Client{}
	}
	return &openAI{base: strings.TrimRight(baseURL, "/"), client: client}
}

// fail maps an error to *Error; a cancelled context always becomes 499.
func fail(ctx context.Context, err error) *Error {
	if ctx.Err() != nil {
		return &Error{Status: 499, FailureCode: "cancelled", Message: "request cancelled"}
	}
	return &Error{Status: 502, FailureCode: "generation_failure", Message: err.Error()}
}

func statusError(resp *http.Response) *Error {
	code := "generation_failure"
	switch resp.StatusCode {
	case 404:
		code = "model_unavailable"
	case 429, 503:
		code = "capacity"
	case 400, 422:
		code = "invalid_request"
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	m := strings.TrimSpace(string(msg))
	if m == "" {
		m = resp.Status
	}
	return &Error{Status: resp.StatusCode, FailureCode: code, Message: m}
}

// Models lists data[].id from GET baseURL + "/v1/models".
func (o *openAI) Models(ctx context.Context) ([]ModelInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.base+"/v1/models", nil)
	if err != nil {
		return nil, &Error{Status: 500, FailureCode: "internal_failure", Message: err.Error()}
	}
	resp, err := o.client.Do(req)
	if err != nil {
		return nil, fail(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, statusError(resp)
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, fail(ctx, err)
	}
	out := make([]ModelInfo, 0, len(list.Data))
	for _, d := range list.Data {
		out = append(out, ModelInfo{ID: d.ID})
	}
	return out, nil
}

// rewriteBody forces streaming with usage on, keeping other keys' bytes.
func rewriteBody(body []byte) ([]byte, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil || top == nil {
		return nil, errors.New("request body is not a JSON object")
	}
	var opts map[string]json.RawMessage
	if raw, ok := top["stream_options"]; ok {
		_ = json.Unmarshal(raw, &opts) // non-object leaves opts nil
	}
	if opts == nil {
		opts = map[string]json.RawMessage{}
	}
	opts["include_usage"] = json.RawMessage("true")
	so, err := json.Marshal(opts)
	if err != nil {
		return nil, err
	}
	top["stream"] = json.RawMessage("true")
	top["stream_options"] = so
	return json.Marshal(top)
}

// Chat streams one completion. Usage comes from the last event whose usage
// is a non-null object; a stream without one is a generation_failure.
func (o *openAI) Chat(ctx context.Context, body []byte, emit func(event []byte) error) (Usage, error) {
	rb, err := rewriteBody(body)
	if err != nil {
		return Usage{}, &Error{Status: 400, FailureCode: "invalid_request", Message: err.Error()}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.base+"/v1/chat/completions", bytes.NewReader(rb))
	if err != nil {
		return Usage{}, &Error{Status: 500, FailureCode: "internal_failure", Message: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := o.client.Do(req)
	if err != nil {
		return Usage{}, fail(ctx, err)
	}
	defer resp.Body.Close() // closing early abandons the upstream call
	if resp.StatusCode/100 != 2 {
		return Usage{}, statusError(resp)
	}

	var (
		usage    Usage
		haveUse  bool
		data     []byte
		haveData bool
	)
	dispatch := func() error {
		if !haveData {
			return nil
		}
		ev := data
		data, haveData = nil, false
		if string(ev) == "[DONE]" {
			return nil
		}
		var probe struct {
			Usage *struct {
				P int `json:"prompt_tokens"`
				C int `json:"completion_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(ev, &probe) == nil && probe.Usage != nil {
			usage, haveUse = Usage{probe.Usage.P, probe.Usage.C}, true
		}
		return emit(ev)
	}

	r := bufio.NewReader(resp.Body)
	for {
		line, rerr := r.ReadBytes('\n') // grows as needed: no line length limit
		line = bytes.TrimRight(line, "\r\n")
		switch {
		case len(line) == 0:
			if err := dispatch(); err != nil {
				return Usage{}, err
			}
		case bytes.HasPrefix(line, []byte("data:")):
			v := bytes.TrimPrefix(line[5:], []byte(" "))
			if haveData {
				data = append(append(data, '\n'), v...)
			} else {
				data, haveData = append([]byte(nil), v...), true
			}
		}
		if rerr != nil {
			if err := dispatch(); err != nil {
				return Usage{}, err
			}
			if rerr != io.EOF {
				return Usage{}, fail(ctx, rerr)
			}
			break
		}
	}
	if ctx.Err() != nil {
		return Usage{}, fail(ctx, ctx.Err())
	}
	if !haveUse {
		return Usage{}, &Error{Status: 502, FailureCode: "generation_failure", Message: "stream ended without usage"}
	}
	return usage, nil
}
