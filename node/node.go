// Package node wires the engine, the provider session and the local API.
package node

import (
	"context"
	"errors"
	"net/http"
	"runtime"
	"time"

	"github.com/owizdom/offshoot/attest"
	"github.com/owizdom/offshoot/engine"
	"github.com/owizdom/offshoot/link"
	"github.com/owizdom/offshoot/localapi"
	"github.com/owizdom/offshoot/router"
	"github.com/owizdom/offshoot/seal"
	"github.com/owizdom/offshoot/wire"
)

// Config selects which parts of the node run.
type Config struct {
	CoordinatorURL string
	EngineURL      string
	Listen         string
	Route          router.Route
	UpstreamURL    string
	AccountKey     string
	MemoryGB       int
	Version        string
	Logf           func(format string, args ...any)
}

// Run starts the enabled parts and blocks until ctx ends or one fails.
func Run(ctx context.Context, cfg Config) error {
	if cfg.CoordinatorURL == "" && cfg.Listen == "" {
		return errors.New("node: set a coordinator URL or a listen address")
	}
	if cfg.Route == "" {
		cfg.Route = router.Local
	}
	if cfg.MemoryGB <= 0 {
		cfg.MemoryGB = 16
	}
	logf := cfg.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	eng := engine.NewOpenAI(cfg.EngineURL, nil)
	infos, err := eng.Models(ctx)
	if err != nil {
		return err
	}
	models := make([]wire.Model, 0, len(infos))
	for _, m := range infos {
		models = append(models, wire.Model{ID: m.ID, SizeBytes: 1, ModelType: "text", Quantization: "unknown"})
	}
	hw := wire.Hardware{
		MachineModel:      runtime.GOOS + "/" + runtime.GOARCH,
		ChipName:          "generic",
		MemoryGB:          cfg.MemoryGB,
		MemoryAvailableGB: float64(cfg.MemoryGB),
		CPUCores:          wire.CPUCores{Total: runtime.NumCPU()},
	}
	keys, err := seal.Generate()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan error, 2)
	parts := 0
	if cfg.CoordinatorURL != "" {
		parts++
		go func() {
			results <- link.Run(ctx, link.Config{
				URL: cfg.CoordinatorURL, Keys: keys, Attester: attest.Devnet(),
				Engine: eng, Hardware: hw, Models: models, Version: cfg.Version, Logf: cfg.Logf,
			})
		}()
	}
	if cfg.Listen != "" {
		parts++
		srv := &http.Server{
			Addr: cfg.Listen,
			Handler: localapi.New(localapi.Config{
				Engine: eng, Route: cfg.Route, UpstreamURL: cfg.UpstreamURL, AccountKey: cfg.AccountKey,
			}),
			ReadHeaderTimeout: 10 * time.Second,
		}
		go func() {
			go func() {
				<-ctx.Done()
				sc, c := context.WithTimeout(context.Background(), 3*time.Second)
				defer c()
				if srv.Shutdown(sc) != nil {
					_ = srv.Close()
				}
			}()
			logf("local API listening on %s", cfg.Listen)
			err := srv.ListenAndServe()
			if errors.Is(err, http.ErrServerClosed) {
				err = ctx.Err()
			}
			results <- err
		}()
	}
	var first error
	for i := 0; i < parts; i++ {
		err := <-results
		if first == nil && err != nil {
			first = err
		}
		cancel()
	}
	if first == nil {
		first = ctx.Err()
	}
	return first
}
