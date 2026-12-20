package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const nodeStubText = "offshoot grafts a branch onto new rootstock"

func newStub(model string) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"object":"list","data":[{"id":%q}]}`, model)
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		send := func(s string) {
			fmt.Fprintf(w, "data: %s\n\n", s)
			if fl != nil {
				fl.Flush()
			}
		}
		head := fmt.Sprintf(`{"id":"chatcmpl-stub","object":"chat.completion.chunk","created":1,"model":%q,`, model)
		send(head + `"choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`)
		words := strings.Split(nodeStubText, " ")
		for i, wd := range words {
			c := wd
			if i < len(words)-1 {
				c += " "
			}
			cj, _ := json.Marshal(c)
			send(head + `"choices":[{"index":0,"delta":{"content":` + string(cj) + `},"finish_reason":null}]}`)
		}
		send(head + `"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		send(head + `"choices":[],"usage":{"prompt_tokens":11,"completion_tokens":7,"total_tokens":18}}`)
		send("[DONE]")
	})
	return httptest.NewServer(mux)
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	return addr
}

var httpc = &http.Client{Timeout: 5 * time.Second}

func waitHealth(t *testing.T, addr string, runErr <-chan error) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-runErr:
			t.Fatalf("node.Run exited early: %v", err)
		default:
		}
		resp, err := httpc.Get("http://" + addr + "/health")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("local API never became healthy")
}

func TestLocalAPIServes(t *testing.T) {
	stub := newStub("m1")
	defer stub.Close()
	addr := freeAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runErr := make(chan error, 1)
	go func() { runErr <- Run(ctx, Config{EngineURL: stub.URL, Listen: addr}) }()
	waitHealth(t, addr, runErr)

	resp, err := httpc.Get("http://" + addr + "/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var models struct {
		Data []struct {
			ID      string `json:"id"`
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &models); err != nil {
		t.Fatalf("models body %q: %v", b, err)
	}
	found := false
	for _, m := range models.Data {
		if m.ID == "m1" && m.OwnedBy == "this-pc" {
			found = true
		}
	}
	if !found {
		t.Fatalf("m1 owned_by this-pc not listed: %s", b)
	}

	req, _ := http.NewRequest("POST", "http://"+addr+"/v1/chat/completions",
		strings.NewReader(`{"model":"m1","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err = httpc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("chat status %d body %s", resp.StatusCode, b)
	}
	var chat struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(b, &chat); err != nil || len(chat.Choices) == 0 {
		t.Fatalf("chat body %q: %v", b, err)
	}
	if chat.Choices[0].Message.Content != nodeStubText {
		t.Fatalf("content %q, want %q", chat.Choices[0].Message.Content, nodeStubText)
	}
}

func TestRunRefusesPublicCoordinator(t *testing.T) {
	stub := newStub("m1")
	defer stub.Close()
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		done <- Run(ctx, Config{
			CoordinatorURL: "wss://api.darkbloom.dev/ws/provider",
			EngineURL:      stub.URL,
		})
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Run returned nil for a public coordinator")
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("want a refusal error, got context error %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return within 2s for a public coordinator")
	}
}

func TestRunReturnsCanceled(t *testing.T) {
	stub := newStub("m1")
	defer stub.Close()
	addr := freeAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runErr := make(chan error, 1)
	go func() { runErr <- Run(ctx, Config{EngineURL: stub.URL, Listen: addr}) }()
	waitHealth(t, addr, runErr)
	cancel()
	select {
	case err := <-runErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

func TestRunNeedsSomethingToDo(t *testing.T) {
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { done <- Run(ctx, Config{EngineURL: "http://127.0.0.1:1"}) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Run returned nil with neither CoordinatorURL nor Listen")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return immediately with nothing enabled")
	}
}

func TestRunEngineUnreachable(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	engineURL := "http://" + l.Addr().String()
	l.Close()
	addr := freeAddr(t)
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { done <- Run(ctx, Config{EngineURL: engineURL, Listen: addr}) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Run returned nil with an unreachable engine")
		}
		if errors.Is(err, context.Canceled) {
			t.Fatalf("want engine error, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not fail within 5s with an unreachable engine")
	}
}
