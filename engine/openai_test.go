package engine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"
)

// Compile-time assertion that NewOpenAI returns an Engine.
var _ Engine = NewOpenAI("http://127.0.0.1:0", nil)

const waitLimit = 2 * time.Second

type recorded struct {
	Method string
	Path   string
	Header http.Header
	Body   []byte
}

type stub struct {
	srv  *httptest.Server
	mu   sync.Mutex
	reqs []recorded
}

func newStub(t *testing.T, h http.HandlerFunc) *stub {
	t.Helper()
	s := &stub{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.reqs = append(s.reqs, recorded{r.Method, r.URL.Path, r.Header.Clone(), b})
		s.mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *stub) requests() []recorded {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recorded(nil), s.reqs...)
}

func startSSE(w http.ResponseWriter) http.Flusher {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	f := w.(http.Flusher)
	f.Flush()
	return f
}

func writeFlush(w http.ResponseWriter, f http.Flusher, s string) {
	_, _ = io.WriteString(w, s)
	f.Flush()
}

// sseScript replies with the given data payloads, each as "data: p\n\n", then [DONE].
func sseScript(payloads ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f := startSSE(w)
		for _, p := range payloads {
			writeFlush(w, f, "data: "+p+"\n\n")
		}
		writeFlush(w, f, "data: [DONE]\n\n")
	}
}

const (
	evtA     = `{"id":"1","choices":[{"delta":{"content":"he"}}],"usage":null}`
	evtB     = `{"id":"1","choices":[{"delta":{"content":"llo"}}],"usage":null}`
	evtUsage = `{"id":"1","choices":[],"usage":{"prompt_tokens":3,"completion_tokens":4}}`
)

func chat(t *testing.T, e Engine, body string) ([]string, Usage, error) {
	t.Helper()
	var got []string
	u, err := e.Chat(context.Background(), []byte(body), func(ev []byte) error {
		got = append(got, string(ev))
		return nil
	})
	return got, u, err
}

func TestChatPostsToChatCompletions(t *testing.T) {
	s := newStub(t, sseScript(evtA, evtUsage))
	_, _, err := chat(t, NewOpenAI(s.srv.URL, nil), `{"model":"m","messages":[]}`)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	reqs := s.requests()
	if len(reqs) != 1 {
		t.Fatalf("want 1 upstream request, got %d", len(reqs))
	}
	if reqs[0].Method != http.MethodPost {
		t.Errorf("method = %q, want POST", reqs[0].Method)
	}
	if reqs[0].Path != "/v1/chat/completions" {
		t.Errorf("path = %q, want /v1/chat/completions", reqs[0].Path)
	}
}

func TestChatRewritesBodyAndPreservesKeys(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"stream false", `{"model":"m","messages":[{"role":"user","content":"hi"}],"max_tokens":16,"x_custom":{"a":[1,2,"z"]},"stream":false}`},
		{"no stream key", `{"model":"m","messages":[{"role":"user","content":"hi"}],"max_tokens":16,"x_custom":{"a":[1,2,"z"]}}`},
		{"include_usage false", `{"model":"m","messages":[{"role":"user","content":"hi"}],"max_tokens":16,"x_custom":{"a":[1,2,"z"]},"stream":true,"stream_options":{"include_usage":false}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newStub(t, sseScript(evtA, evtUsage))
			if _, _, err := chat(t, NewOpenAI(s.srv.URL, nil), tc.body); err != nil {
				t.Fatalf("Chat: %v", err)
			}
			reqs := s.requests()
			if len(reqs) != 1 {
				t.Fatalf("want 1 request, got %d", len(reqs))
			}
			var sent, orig map[string]any
			if err := json.Unmarshal(reqs[0].Body, &sent); err != nil {
				t.Fatalf("forwarded body is not JSON: %v: %s", err, reqs[0].Body)
			}
			if err := json.Unmarshal([]byte(tc.body), &orig); err != nil {
				t.Fatal(err)
			}
			if sent["stream"] != true {
				t.Errorf("stream = %v, want true", sent["stream"])
			}
			so, ok := sent["stream_options"].(map[string]any)
			if !ok || so["include_usage"] != true {
				t.Errorf("stream_options = %v, want include_usage true", sent["stream_options"])
			}
			for _, k := range []string{"model", "messages", "max_tokens", "x_custom"} {
				if !reflect.DeepEqual(sent[k], orig[k]) {
					t.Errorf("key %q changed: sent %v, original %v", k, sent[k], orig[k])
				}
			}
		})
	}
}

func TestChatEmitsPayloadsInOrder(t *testing.T) {
	s := newStub(t, sseScript(evtA, evtB, evtUsage))
	got, _, err := chat(t, NewOpenAI(s.srv.URL, nil), `{"model":"m"}`)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	want := []string{evtA, evtB, evtUsage}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("emitted %q, want %q", got, want)
	}
}

func TestChatNeverEmitsDoneCommentsOrBlankLines(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, r *http.Request) {
		f := startSSE(w)
		writeFlush(w, f, ": keepalive\n\n")
		writeFlush(w, f, "\n\n")
		writeFlush(w, f, "data: "+evtA+"\n\n")
		writeFlush(w, f, ": keepalive\n")
		writeFlush(w, f, "\n")
		writeFlush(w, f, "data: "+evtUsage+"\n\n")
		writeFlush(w, f, "\n")
		writeFlush(w, f, "data: [DONE]\n\n")
	})
	got, u, err := chat(t, NewOpenAI(s.srv.URL, nil), `{"model":"m"}`)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	want := []string{evtA, evtUsage}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("emitted %q, want %q", got, want)
	}
	if u != (Usage{PromptTokens: 3, CompletionTokens: 4}) {
		t.Errorf("usage = %+v", u)
	}
}

func TestChatEventSplitAcrossWrites(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, r *http.Request) {
		f := startSSE(w)
		writeFlush(w, f, `data: {"id":"1","choi`)
		time.Sleep(20 * time.Millisecond)
		writeFlush(w, f, `ces":[],"usage":{"prompt_tokens":1,"completion_tokens":2}}`)
		time.Sleep(20 * time.Millisecond)
		writeFlush(w, f, "\n")
		time.Sleep(20 * time.Millisecond)
		writeFlush(w, f, "\ndata: [DONE]\n\n")
	})
	got, u, err := chat(t, NewOpenAI(s.srv.URL, nil), `{"model":"m"}`)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	want := []string{`{"id":"1","choices":[],"usage":{"prompt_tokens":1,"completion_tokens":2}}`}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("emitted %q, want %q", got, want)
	}
	if u != (Usage{PromptTokens: 1, CompletionTokens: 2}) {
		t.Errorf("usage = %+v", u)
	}
}

func TestChatUsageFromLastNonNullUsageEvent(t *testing.T) {
	first := `{"id":"1","choices":[],"usage":{"prompt_tokens":1,"completion_tokens":1}}`
	last := `{"id":"1","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":20}}`
	trailing := `{"id":"1","choices":[],"usage":null}`
	s := newStub(t, sseScript(evtA, first, evtB, last, trailing))
	got, u, err := chat(t, NewOpenAI(s.srv.URL, nil), `{"model":"m"}`)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if len(got) != 5 {
		t.Errorf("emitted %d events, want 5", len(got))
	}
	if u != (Usage{PromptTokens: 10, CompletionTokens: 20}) {
		t.Errorf("usage = %+v, want {10 20}", u)
	}
}

func TestChatEmitErrorStopsAndIsReturned(t *testing.T) {
	sentinel := errors.New("sink closed")
	disconnected := make(chan struct{})
	s := newStub(t, func(w http.ResponseWriter, r *http.Request) {
		f := startSSE(w)
		writeFlush(w, f, "data: "+evtA+"\n\n")
		select {
		case <-r.Context().Done():
			close(disconnected)
		case <-time.After(waitLimit):
		}
	})
	calls := 0
	_, err := NewOpenAI(s.srv.URL, nil).Chat(context.Background(), []byte(`{"model":"m"}`), func([]byte) error {
		calls++
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want errors.Is sentinel", err)
	}
	if calls != 1 {
		t.Errorf("emit called %d times, want 1", calls)
	}
	select {
	case <-disconnected:
	case <-time.After(waitLimit):
		t.Error("upstream request was not abandoned after emit error")
	}
}

func TestChatCancelMidStream(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := newStub(t, func(w http.ResponseWriter, r *http.Request) {
		f := startSSE(w)
		writeFlush(w, f, "data: "+evtA+"\n\n")
		select {
		case <-r.Context().Done():
		case <-time.After(waitLimit):
		}
	})
	_, err := NewOpenAI(s.srv.URL, nil).Chat(ctx, []byte(`{"model":"m"}`), func([]byte) error {
		cancel()
		return nil
	})
	var ee *Error
	if !errors.As(err, &ee) {
		t.Fatalf("err = %v (%T), want *Error", err, err)
	}
	if ee.FailureCode != "cancelled" {
		t.Errorf("FailureCode = %q, want cancelled", ee.FailureCode)
	}
	if ee.Status != 499 {
		t.Errorf("Status = %d, want 499", ee.Status)
	}
	if ee.Error() == "" {
		t.Error("Error() is empty")
	}
}

func TestChatUpstreamFailureMapping(t *testing.T) {
	cases := []struct {
		status int
		code   string
	}{
		{404, "model_unavailable"},
		{429, "capacity"},
		{503, "capacity"},
		{400, "invalid_request"},
		{422, "invalid_request"},
		{500, "generation_failure"},
		{502, "generation_failure"},
	}
	for _, tc := range cases {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			s := newStub(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, `{"error":{"message":"nope"}}`)
			})
			got, _, err := chat(t, NewOpenAI(s.srv.URL, nil), `{"model":"m"}`)
			if len(got) != 0 {
				t.Errorf("emitted %d events on a failed request", len(got))
			}
			var ee *Error
			if !errors.As(err, &ee) {
				t.Fatalf("err = %v (%T), want *Error", err, err)
			}
			if ee.FailureCode != tc.code {
				t.Errorf("FailureCode = %q, want %q", ee.FailureCode, tc.code)
			}
			if ee.Status != tc.status {
				t.Errorf("Status = %d, want %d", ee.Status, tc.status)
			}
			if err.Error() == "" {
				t.Error("Error() is empty")
			}
		})
	}
}

func TestChatConnectionRefused(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, _, err := chat(t, NewOpenAI(url, nil), `{"model":"m"}`)
	var ee *Error
	if !errors.As(err, &ee) {
		t.Fatalf("err = %v (%T), want *Error", err, err)
	}
	if ee.FailureCode != "generation_failure" {
		t.Errorf("FailureCode = %q, want generation_failure", ee.FailureCode)
	}
	if ee.Error() == "" {
		t.Error("Error() is empty")
	}
}

func TestChatStreamEndsWithoutUsage(t *testing.T) {
	cases := map[string][]string{
		"no events":       {},
		"only null usage": {evtA, evtB},
	}
	for name, payloads := range cases {
		t.Run(name, func(t *testing.T) {
			s := newStub(t, sseScript(payloads...))
			_, _, err := chat(t, NewOpenAI(s.srv.URL, nil), `{"model":"m"}`)
			var ee *Error
			if !errors.As(err, &ee) {
				t.Fatalf("err = %v (%T), want *Error", err, err)
			}
			if ee.FailureCode != "generation_failure" {
				t.Errorf("FailureCode = %q, want generation_failure", ee.FailureCode)
			}
			if ee.Error() == "" {
				t.Error("Error() is empty")
			}
		})
	}
}

func TestModelsListsIDsInOrder(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"a"},{"id":"b"}]}`)
	})
	got, err := NewOpenAI(s.srv.URL, nil).Models(context.Background())
	if err != nil {
		t.Fatalf("Models: %v", err)
	}
	want := []ModelInfo{{ID: "a"}, {ID: "b"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("models = %+v, want %+v", got, want)
	}
	reqs := s.requests()
	if len(reqs) != 1 || reqs[0].Method != http.MethodGet || reqs[0].Path != "/v1/models" {
		t.Fatalf("requests = %+v, want one GET /v1/models", reqs)
	}
}

func TestModelsNon200IsError(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"a"}]}`)
	})
	got, err := NewOpenAI(s.srv.URL, nil).Models(context.Background())
	if err == nil {
		t.Fatalf("want error on 500, got models %+v", got)
	}
}
