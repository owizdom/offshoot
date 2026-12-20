//go:build devnet

package devnet

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/owizdom/offshoot/node"
)

const stubText = "offshoot grafts a branch onto new rootstock"

var (
	testNet     *Net
	stubChats   atomic.Int64
	coordLogDir string
	coordLog    string
	nodeErr     atomic.Value // string
)

func newStub(model string) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"object":"list","data":[{"id":%q}]}`, model)
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		stubChats.Add(1)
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
		words := strings.Split(stubText, " ")
		for i, wd := range words {
			c := wd
			if i < len(words)-1 {
				c += " "
			}
			cj, _ := json.Marshal(c)
			send(head + `"choices":[{"index":0,"delta":{"content":` + string(cj) + `},"finish_reason":null}]}`)
			time.Sleep(20 * time.Millisecond)
		}
		send(head + `"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		send(head + `"choices":[],"usage":{"prompt_tokens":11,"completion_tokens":7,"total_tokens":18}}`)
		send("[DONE]")
	})
	return httptest.NewServer(mux)
}

func chatReq(ctx context.Context, stream bool) (*http.Request, error) {
	body := map[string]any{
		"model":      testNet.ModelID,
		"messages":   []map[string]string{{"role": "user", "content": "hi"}},
		"max_tokens": 32,
	}
	if stream {
		body["stream"] = true
	}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, testNet.BaseURL+"/v1/chat/completions", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+testNet.AdminKey)
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

func TestMain(m *testing.M) {
	os.Exit(runMain(m))
}

func runMain(m *testing.M) int {
	var err error
	coordLogDir, err = os.MkdirTemp("", "offshoot-devnet-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mkdirtemp:", err)
		return 1
	}
	coordLog = filepath.Join(coordLogDir, "coordinator.log")
	defer os.RemoveAll(coordLogDir)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	testNet, err = Start(ctx, Options{ModelID: "offshoot/devnet-stub", LogPath: coordLog})
	if err != nil {
		fmt.Fprintln(os.Stderr, "devnet.Start:", err, "log:", coordLog)
		return 1
	}
	defer testNet.Stop()

	stub := newStub("offshoot/devnet-stub")
	defer stub.Close()

	nodeDone := make(chan struct{})
	go func() {
		defer close(nodeDone)
		err := node.Run(ctx, node.Config{
			CoordinatorURL: testNet.ProviderURL,
			EngineURL:      stub.URL,
			MemoryGB:       16,
			Version:        "0.1.0-devnet",
		})
		if err != nil && ctx.Err() == nil {
			nodeErr.Store(err.Error())
		}
	}()
	defer func() { cancel(); <-nodeDone }()

	if msg := waitRoutable(); msg != "" {
		fmt.Fprintln(os.Stderr, "provider never became routable:", msg, "coordinator log:", coordLog)
		if v, ok := nodeErr.Load().(string); ok {
			fmt.Fprintln(os.Stderr, "node.Run error:", v)
		}
		return 1
	}
	stubChats.Store(0)

	code := m.Run()
	if code != 0 {
		fmt.Fprintln(os.Stderr, "coordinator log:", coordLog)
		// keep the log when failing
		_ = os.Rename(coordLog, coordLog+".keep")
		fmt.Fprintln(os.Stderr, "log preserved at:", coordLog+".keep")
	}
	return code
}

func waitRoutable() string {
	client := &http.Client{Timeout: 10 * time.Second}
	deadline := time.Now().Add(60 * time.Second)
	last := "no response"
	for time.Now().Before(deadline) {
		ctx, c := context.WithTimeout(context.Background(), 10*time.Second)
		req, err := chatReq(ctx, false)
		if err == nil {
			resp, err := client.Do(req)
			if err == nil {
				b, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				if resp.StatusCode == 200 {
					c()
					return ""
				}
				last = fmt.Sprintf("status %d body %s", resp.StatusCode, b)
			} else {
				last = err.Error()
			}
		}
		c()
		time.Sleep(250 * time.Millisecond)
	}
	return last
}

func doNonStream(t *testing.T) (int, []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := chatReq(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("request: %v (coordinator log: %s)", err, coordLog)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func contentOf(t *testing.T, b []byte) string {
	t.Helper()
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(b, &out); err != nil || len(out.Choices) == 0 {
		t.Fatalf("bad response body %q: %v (coordinator log: %s)", b, err, coordLog)
	}
	return out.Choices[0].Message.Content
}

func TestNonStreaming(t *testing.T) {
	before := stubChats.Load()
	status, b := doNonStream(t)
	if status != 200 {
		t.Fatalf("status %d body %s (coordinator log: %s)", status, b, coordLog)
	}
	if got := contentOf(t, b); got != stubText {
		t.Fatalf("content %q, want %q", got, stubText)
	}
	var u struct {
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(b, &u); err != nil {
		t.Fatal(err)
	}
	if u.Usage.PromptTokens != 11 || u.Usage.CompletionTokens != 7 {
		t.Fatalf("usage %+v, want 11/7 (body %s)", u.Usage, b)
	}
	if stubChats.Load() <= before {
		t.Fatal("stub engine was not called")
	}
}

func TestStreaming(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := chatReq(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("request: %v (coordinator log: %s)", err, coordLog)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status %d body %s (coordinator log: %s)", resp.StatusCode, b, coordLog)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content-type %q", ct)
	}
	var datas []string
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		if line := sc.Text(); strings.HasPrefix(line, "data:") {
			datas = append(datas, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("read stream: %v", err)
	}
	if len(datas) == 0 {
		t.Fatal("no data events")
	}
	done := 0
	for _, d := range datas {
		if d == "[DONE]" {
			done++
		}
	}
	if done != 1 || datas[len(datas)-1] != "[DONE]" {
		t.Fatalf("want exactly one [DONE] as last data line, got %d (events: %v)", done, datas)
	}
	var sb strings.Builder
	for _, d := range datas {
		if d == "[DONE]" {
			continue
		}
		var ev struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(d), &ev); err != nil {
			t.Fatalf("bad event %q: %v", d, err)
		}
		if len(ev.Choices) > 0 {
			sb.WriteString(ev.Choices[0].Delta.Content)
		}
	}
	if sb.String() != stubText {
		t.Fatalf("streamed text %q, want %q", sb.String(), stubText)
	}
}

func TestSequentialRequests(t *testing.T) {
	for i := 0; i < 5; i++ {
		status, b := doNonStream(t)
		if status != 200 {
			t.Fatalf("request %d: status %d body %s (coordinator log: %s)", i, status, b, coordLog)
		}
		if got := contentOf(t, b); got != stubText {
			t.Fatalf("request %d: content %q", i, got)
		}
	}
}

func TestConsumerCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	req, err := chatReq(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		cancel()
		t.Fatalf("request: %v (coordinator log: %s)", err, coordLog)
	}
	sc := bufio.NewScanner(resp.Body)
	got := false
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "data:") {
			got = true
			break
		}
	}
	cancel()
	resp.Body.Close()
	if !got {
		t.Fatal("no data event before cancelling")
	}

	deadline := time.Now().Add(30 * time.Second)
	for {
		status, b := doNonStream(t)
		if status == 200 && contentOf(t, b) == stubText {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("provider not healthy after cancel: status %d body %s (coordinator log: %s)", status, b, coordLog)
		}
		time.Sleep(250 * time.Millisecond)
	}
}
