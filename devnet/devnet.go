//go:build devnet

// Package devnet boots the pinned public coordinator on loopback for tests.
package devnet

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Options configures Start.
type Options struct {
	CoordinatorBin string
	ModelID        string
	LogPath        string
}

// Net describes a running devnet.
type Net struct {
	BaseURL     string
	ProviderURL string
	AdminKey    string
	ModelID     string

	cmd     *exec.Cmd
	done    chan struct{}
	static  *http.Server
	tmpDir  string
	logFile *os.File
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func defaultBin() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			name := "coordinator"
			if runtime.GOOS == "windows" {
				name += ".exe"
			}
			return filepath.Join(dir, ".ref", "bin", name), nil
		}
		p := filepath.Dir(dir)
		if p == dir {
			return "", errors.New("devnet: go.mod not found above the working directory")
		}
		dir = p
	}
}

var slugRe = regexp.MustCompile(`[^0-9A-Za-z._-]`)

func slugOf(id string) string {
	s := strings.Trim(slugRe.ReplaceAllString(id, "-"), "-")
	sum := sha256.Sum256([]byte(id))
	return s + "--" + hex.EncodeToString(sum[:])[:12]
}

type manifestFile struct {
	Path      string `json:"path"`
	SizeBytes int    `json:"size_bytes"`
	SHA256    string `json:"sha256"`
	Role      string `json:"role"`
}

// writeCatalog writes the manifest and files under dir.
func writeCatalog(dir, modelID, version string) error {
	prefix := "v2/" + slugOf(modelID) + "/" + version
	root := filepath.Join(dir, filepath.FromSlash(prefix))
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	contents := map[string][]byte{
		"config.json":       []byte(`{"model_type":"stub"}`),
		"model.safetensors": []byte("offshoot devnet stub weights"),
	}
	roles := map[string]string{"config.json": "config", "model.safetensors": "weights"}
	var files []manifestFile
	for p, c := range contents {
		if err := os.WriteFile(filepath.Join(root, p), c, 0o644); err != nil {
			return err
		}
		sum := sha256.Sum256(c)
		files = append(files, manifestFile{p, len(c), hex.EncodeToString(sum[:]), roles[p]})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	agg := sha256.New()
	total := 0
	for _, f := range files {
		raw, _ := hex.DecodeString(f.SHA256)
		agg.Write(raw)
		total += f.SizeBytes
	}
	m := map[string]any{
		"schema_version": 1, "model_id": modelID, "version": version, "r2_prefix": prefix,
		"files": files, "file_count": len(files), "total_size_bytes": total,
		"aggregate_sha256": hex.EncodeToString(agg.Sum(nil)),
	}
	b, _ := json.Marshal(m)
	return os.WriteFile(filepath.Join(root, "manifest.json"), b, 0o644)
}

func call(ctx context.Context, key, url string, body any, want int) error {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		return fmt.Errorf("devnet: POST %s: status %d, want %d: %s", url, resp.StatusCode, want, rb)
	}
	return nil
}

// Start boots the coordinator and seeds the catalog and balance.
func Start(ctx context.Context, opts Options) (n *Net, err error) {
	if opts.ModelID == "" {
		return nil, errors.New("devnet: ModelID is required")
	}
	bin := opts.CoordinatorBin
	if bin == "" {
		if bin, err = defaultBin(); err != nil {
			return nil, err
		}
	}
	if _, err := os.Stat(bin); err != nil {
		return nil, fmt.Errorf("devnet: coordinator binary %s missing (%v); run: bash devnet/fetch-coordinator.sh", bin, err)
	}
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	cdnPort, err := freePort()
	if err != nil {
		return nil, err
	}
	n = &Net{
		BaseURL:     "http://127.0.0.1:" + strconv.Itoa(port),
		ProviderURL: "ws://127.0.0.1:" + strconv.Itoa(port) + "/ws/provider",
		AdminKey:    "tsk-" + randHex(16),
		ModelID:     opts.ModelID,
	}
	defer func() {
		if err != nil {
			n.Stop()
			n = nil
		}
	}()
	if n.tmpDir, err = os.MkdirTemp("", "offshoot-cdn-"); err != nil {
		return n, err
	}
	const version = "1"
	if err = writeCatalog(n.tmpDir, opts.ModelID, version); err != nil {
		return n, err
	}
	cdnL, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(cdnPort))
	if err != nil {
		return n, err
	}
	n.static = &http.Server{Handler: http.FileServer(http.Dir(n.tmpDir)), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = n.static.Serve(cdnL) }()

	if opts.LogPath != "" {
		n.logFile, err = os.Create(opts.LogPath)
	} else {
		n.logFile, err = os.CreateTemp("", "offshoot-coordinator-*.log")
	}
	if err != nil {
		return n, err
	}
	env := []string{}
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "EIGENINFERENCE_") || strings.HasPrefix(kv, "APNS_") || strings.HasPrefix(kv, "MODEL_REGISTRY_") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"EIGENINFERENCE_ALLOW_MEMORY_STORE=true",
		"EIGENINFERENCE_DEPLOYMENT_ENVIRONMENT=development",
		"EIGENINFERENCE_ADMIN_KEY="+n.AdminKey,
		"EIGENINFERENCE_MIN_TRUST=none",
		"EIGENINFERENCE_PORT="+strconv.Itoa(port),
		"MODEL_REGISTRY_CDN_BASE_URL=http://127.0.0.1:"+strconv.Itoa(cdnPort),
	)
	n.cmd = exec.Command(bin)
	n.cmd.Env = env
	n.cmd.Stdout = n.logFile
	n.cmd.Stderr = n.logFile
	if err = n.cmd.Start(); err != nil {
		return n, err
	}
	n.done = make(chan struct{})
	go func() { _ = n.cmd.Wait(); close(n.done) }()

	deadline := time.Now().Add(30 * time.Second)
	for {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		select {
		case <-n.done:
			return n, fmt.Errorf("devnet: coordinator exited during startup (log %s)", n.logFile.Name())
		default:
		}
		resp, gerr := http.Get(n.BaseURL + "/health")
		if gerr == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				break
			}
		}
		if time.Now().After(deadline) {
			return n, fmt.Errorf("devnet: coordinator not healthy within 30s (log %s)", n.logFile.Name())
		}
		time.Sleep(100 * time.Millisecond)
	}

	err = call(ctx, n.AdminKey, n.BaseURL+"/v1/admin/models/register", map[string]any{
		"model_id": opts.ModelID, "version": version, "display_name": opts.ModelID,
		"quantization": "unknown", "max_context_length": 4096, "max_output_length": 1024,
		"min_ram_gb": 1, "input_price": 1000, "output_price": 1000, "promote": true,
	}, 200)
	if err != nil {
		return n, err
	}
	code := "offshoot-" + randHex(8)
	if err = call(ctx, n.AdminKey, n.BaseURL+"/v1/admin/invite-codes",
		map[string]any{"code": code, "amount_usd": 10, "max_uses": 1}, 201); err != nil {
		return n, err
	}
	if err = call(ctx, n.AdminKey, n.BaseURL+"/v1/invite/redeem", map[string]any{"code": code}, 200); err != nil {
		return n, err
	}
	return n, nil
}

// Stop ends the coordinator and the static server.
func (n *Net) Stop() {
	if n == nil {
		return
	}
	if n.cmd != nil && n.cmd.Process != nil && n.done != nil {
		_ = n.cmd.Process.Signal(os.Interrupt)
		select {
		case <-n.done:
		case <-time.After(5 * time.Second):
			_ = n.cmd.Process.Kill()
			<-n.done
		}
	}
	if n.static != nil {
		sc, c := context.WithTimeout(context.Background(), 2*time.Second)
		_ = n.static.Shutdown(sc)
		c()
	}
	if n.logFile != nil {
		_ = n.logFile.Close()
	}
	if n.tmpDir != "" {
		_ = os.RemoveAll(n.tmpDir)
	}
}
