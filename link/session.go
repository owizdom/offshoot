package link

import (
	"context"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/owizdom/offshoot/wire"
)

const writeTimeout = 10 * time.Second

type session struct {
	cfg  Config
	ctx  context.Context
	conn *websocket.Conn
	wmu  sync.Mutex
	wg   sync.WaitGroup

	jmu  sync.Mutex
	jobs map[string]*job
}

type job struct {
	model  string // "" when unknown
	cancel context.CancelFunc
	// cancelled is set when a cancel frame arrived; guarded by session.jmu.
	cancelled bool
	// opened is set, together with model, once the body has been opened; a
	// job that is not yet opened is invisible to heartbeats. Guarded by jmu.
	opened bool
}

// send marshals msg and writes it as one text frame.
func (s *session) send(msg any) error {
	b, err := wire.Marshal(msg)
	if err != nil {
		return err
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	ctx, cancel := context.WithTimeout(s.ctx, writeTimeout)
	defer cancel()
	return s.conn.Write(ctx, websocket.MessageText, b)
}

// runSession runs one connection and reports whether register was sent.
func runSession(parent context.Context, cfg Config, conn *websocket.Conn) (bool, error) {
	ctx, cancel := context.WithCancel(parent)
	s := &session{cfg: cfg, ctx: ctx, conn: conn, jobs: map[string]*job{}}
	defer func() {
		cancel()
		conn.CloseNow()
		s.cancelAll()
		s.wg.Wait()
	}()

	cl := cfg.Attester.Claims()
	reg := wire.Register{
		Hardware:                cfg.Hardware,
		Models:                  cfg.Models,
		Backend:                 cl.Backend,
		Version:                 cfg.Version,
		PublicKey:               cfg.Keys.PublicBase64(),
		EncryptedResponseChunks: true,
		PrivacyCapabilities:     cl.Privacy,
	}
	if err := s.send(&reg); err != nil {
		return false, err
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.heartbeats()
	}()
	return true, s.readLoop()
}

func (s *session) cancelAll() {
	s.jmu.Lock()
	defer s.jmu.Unlock()
	for _, j := range s.jobs {
		j.cancel()
	}
}

func (s *session) readLoop() error {
	for {
		typ, data, err := s.conn.Read(s.ctx)
		if err != nil {
			return err
		}
		if typ != websocket.MessageText {
			continue
		}
		ft, err := wire.PeekType(data)
		if err != nil {
			continue
		}
		switch ft {
		case wire.TypeAttestationChallenge:
			var ch wire.AttestationChallenge
			if wire.Unmarshal(data, &ch) != nil {
				continue
			}
			sig, err := s.cfg.Attester.Sign(ch.Nonce)
			if err != nil {
				s.cfg.logf("link: sign: %v", err)
				continue
			}
			cl := s.cfg.Attester.Claims()
			if err := s.send(&wire.AttestationResponse{
				Nonce: ch.Nonce, Signature: sig, PublicKey: s.cfg.Keys.PublicBase64(),
				SIPEnabled: cl.SIPEnabled, SecureBootEnabled: cl.SecureBootEnabled,
				RDMADisabled: cl.RDMADisabled,
			}); err != nil {
				return err
			}
		case wire.TypeInferenceRequest:
			var req wire.InferenceRequest
			if wire.Unmarshal(data, &req) != nil || req.RequestID == "" {
				continue
			}
			s.startJob(req)
		case wire.TypeCancel:
			var c wire.Cancel
			if wire.Unmarshal(data, &c) != nil {
				continue
			}
			s.jmu.Lock()
			if j := s.jobs[c.RequestID]; j != nil {
				j.cancelled = true
				j.cancel()
			}
			s.jmu.Unlock()
		}
	}
}

func (s *session) heartbeats() {
	t := time.NewTicker(s.cfg.HeartbeatEvery)
	defer t.Stop()
	var seq uint64
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		}
		seq++
		if err := s.send(s.heartbeat(seq)); err != nil {
			return
		}
	}
}

func (s *session) heartbeat(seq uint64) *wire.Heartbeat {
	running := map[string]int{}
	var active *string
	s.jmu.Lock()
	for _, j := range s.jobs {
		if j.model != "" {
			running[j.model]++
			if active == nil {
				m := j.model
				active = &m
			}
		}
	}
	serving := false
	for _, j := range s.jobs {
		if j.opened {
			serving = true
			break
		}
	}
	s.jmu.Unlock()

	slots := make([]wire.Slot, 0, len(s.cfg.Models))
	for _, m := range s.cfg.Models {
		sl := wire.Slot{Model: m.ID, State: "idle"}
		if n := running[m.ID]; n > 0 {
			sl.State, sl.NumRunning = "running", n
		}
		slots = append(slots, sl)
	}
	status := "idle"
	if serving {
		status = "serving"
	}
	return &wire.Heartbeat{
		Status:        status,
		ActiveModel:   active,
		SystemMetrics: wire.SystemMetrics{ThermalState: "nominal"},
		BackendCapacity: &wire.BackendCapacity{
			Slots:       slots,
			CapacitySeq: seq,
		},
	}
}
