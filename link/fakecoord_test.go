package link_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/nacl/box"
)

// frame is one inbound frame the fake coordinator decoded, tagged with the
// 1-based index of the connection it arrived on.
type frame struct {
	conn int
	m    map[string]any
	at   time.Time
}

type fakeCoord struct {
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	conns  int
	cur    *websocket.Conn
	frames []frame
}

func newFakeCoord(t *testing.T) *fakeCoord {
	t.Helper()
	fc := &fakeCoord{t: t}
	mux := http.NewServeMux()
	mux.HandleFunc("/ws/provider", fc.handle)
	fc.srv = httptest.NewServer(mux)
	t.Cleanup(fc.srv.Close)
	t.Cleanup(func() {
		fc.mu.Lock()
		c := fc.cur
		fc.mu.Unlock()
		if c != nil {
			c.CloseNow()
		}
	})
	return fc
}

func (fc *fakeCoord) url() string {
	return "ws" + strings.TrimPrefix(fc.srv.URL, "http") + "/ws/provider"
}

func (fc *fakeCoord) handle(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(32 << 20)
	fc.mu.Lock()
	fc.conns++
	idx := fc.conns
	fc.cur = c
	fc.mu.Unlock()
	for {
		typ, data, err := c.Read(r.Context())
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		var m map[string]any
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		fc.mu.Lock()
		fc.frames = append(fc.frames, frame{conn: idx, m: m, at: time.Now()})
		fc.mu.Unlock()
	}
}

func (fc *fakeCoord) connCount() int {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	return fc.conns
}

func (fc *fakeCoord) snapshot() []frame {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	return append([]frame(nil), fc.frames...)
}

func (fc *fakeCoord) current() *websocket.Conn {
	eventually(fc.t, 3*time.Second, func() bool {
		fc.mu.Lock()
		defer fc.mu.Unlock()
		return fc.cur != nil
	}, "no provider connection arrived")
	fc.mu.Lock()
	defer fc.mu.Unlock()
	return fc.cur
}

// sendRaw writes one text frame holding s.
func (fc *fakeCoord) sendRaw(s string) {
	fc.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := fc.current().Write(ctx, websocket.MessageText, []byte(s)); err != nil {
		fc.t.Fatalf("fake coordinator write: %v", err)
	}
}

func (fc *fakeCoord) send(m map[string]any) {
	fc.t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		fc.t.Fatal(err)
	}
	fc.sendRaw(string(b))
}

func (fc *fakeCoord) closeConn() {
	fc.current().Close(websocket.StatusGoingAway, "bye")
}

// waitFrame waits for a frame at index >= from satisfying pred and returns it
// with its index.
func (fc *fakeCoord) waitFrame(from int, msg string, pred func(frame) bool) (frame, int) {
	fc.t.Helper()
	var got frame
	at := -1
	eventually(fc.t, 4*time.Second, func() bool {
		fs := fc.snapshot()
		for i := from; i < len(fs); i++ {
			if pred(fs[i]) {
				got, at = fs[i], i
				return true
			}
		}
		return false
	}, msg)
	return got, at
}

func (fc *fakeCoord) waitType(typ string) frame {
	fc.t.Helper()
	f, _ := fc.waitFrame(0, "no "+typ+" frame arrived", func(f frame) bool { return f.m["type"] == typ })
	return f
}

func (fc *fakeCoord) waitReq(id, typ string) frame {
	fc.t.Helper()
	f, _ := fc.waitFrame(0, "no "+typ+" frame for "+id, func(f frame) bool {
		return f.m["type"] == typ && f.m["request_id"] == id
	})
	return f
}

// waitTerminal waits for the first inference_complete or inference_error for id.
func (fc *fakeCoord) waitTerminal(id string) map[string]any {
	fc.t.Helper()
	f, _ := fc.waitFrame(0, "no terminal frame for "+id, func(f frame) bool {
		return f.m["request_id"] == id &&
			(f.m["type"] == "inference_complete" || f.m["type"] == "inference_error")
	})
	return f.m
}

func ofType(fs []frame, typ string) []map[string]any {
	var out []map[string]any
	for _, f := range fs {
		if f.m["type"] == typ {
			out = append(out, f.m)
		}
	}
	return out
}

func forReq(fs []frame, id string) []map[string]any {
	var out []map[string]any
	for _, f := range fs {
		if f.m["request_id"] == id {
			out = append(out, f.m)
		}
	}
	return out
}

func terminals(fs []frame, id string) []map[string]any {
	var out []map[string]any
	for _, m := range forReq(fs, id) {
		if m["type"] == "inference_complete" || m["type"] == "inference_error" {
			out = append(out, m)
		}
	}
	return out
}

// eventually polls cond every 10 ms until it holds or d elapses.
func eventually(t *testing.T, d time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %v: %s", d, msg)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// settle gives stray frames a moment to arrive, in 10 ms steps.
func settle() {
	for i := 0; i < 10; i++ {
		time.Sleep(10 * time.Millisecond)
	}
}

func decodeKey(t *testing.T, b64 string) [32]byte {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(raw) != 32 {
		t.Fatalf("bad key %q: len=%d err=%v", b64, len(raw), err)
	}
	var k [32]byte
	copy(k[:], raw)
	return k
}

// sealRequest seals plaintext to the node's public key as the coordinator
// does: fresh ephemeral pair, 24-byte nonce prefix, box output.
func sealRequest(t *testing.T, nodePub string, plaintext []byte) (map[string]any, *[32]byte) {
	t.Helper()
	pub := decodeKey(t, nodePub)
	ephPub, ephSec, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var nonce [24]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	out := box.Seal(nonce[:], plaintext, &nonce, &pub, ephSec)
	return map[string]any{
		"ephemeral_public_key": base64.StdEncoding.EncodeToString(ephPub[:]),
		"ciphertext":           base64.StdEncoding.EncodeToString(out),
	}, ephSec
}

// openChunk opens a node response chunk with the request's ephemeral secret.
func openChunk(t *testing.T, chunk map[string]any, nodePub string, ephSec *[32]byte) string {
	t.Helper()
	if _, plain := chunk["data"]; plain {
		t.Fatalf("chunk carries a plaintext data key: %v", chunk)
	}
	ed, ok := chunk["encrypted_data"].(map[string]any)
	if !ok {
		t.Fatalf("chunk has no encrypted_data object: %v", chunk)
	}
	if ed["ephemeral_public_key"] != nodePub {
		t.Fatalf("chunk ephemeral_public_key = %v, want node key %s", ed["ephemeral_public_key"], nodePub)
	}
	ct, err := base64.StdEncoding.DecodeString(ed["ciphertext"].(string))
	if err != nil || len(ct) < 24+box.Overhead {
		t.Fatalf("bad chunk ciphertext: len=%d err=%v", len(ct), err)
	}
	var nonce [24]byte
	copy(nonce[:], ct[:24])
	pub := decodeKey(t, nodePub)
	plain, ok := box.Open(nil, ct[24:], &nonce, &pub, ephSec)
	if !ok {
		t.Fatal("chunk does not open with the request secret and node public key")
	}
	return string(plain)
}

func garbageSealed(t *testing.T) map[string]any {
	t.Helper()
	ephPub, _, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	junk := make([]byte, 64)
	rand.Read(junk)
	return map[string]any{
		"ephemeral_public_key": base64.StdEncoding.EncodeToString(ephPub[:]),
		"ciphertext":           base64.StdEncoding.EncodeToString(junk),
	}
}
