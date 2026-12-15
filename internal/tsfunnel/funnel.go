package tsfunnel

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	"tailscale.com/tsnet"

	"webos-mcp/internal/config"
)

type Status struct {
	Enabled   bool   `json:"enabled"`
	State     string `json:"state"`
	Hostname  string `json:"hostname"`
	AuthURL   string `json:"auth_url,omitempty"`
	PublicURL string `json:"public_url,omitempty"`
	Error     string `json:"error,omitempty"`
}

type Runner struct {
	mu       sync.RWMutex
	status   Status
	srv      *tsnet.Server
	store    *config.Store
	handler  http.Handler
	dir      string
	hostname string

	runMu     sync.Mutex
	parentCtx context.Context
	runCancel context.CancelFunc
	doneCh    chan struct{}
}

func New(hostname, dir string, store *config.Store, handler http.Handler) *Runner {
	en, host := store.TailscaleConfig(true, hostname)
	initState := "starting"
	if !en {
		initState = "disabled"
	}
	return &Runner{
		status: Status{
			Enabled:  en,
			State:    initState,
			Hostname: host,
		},
		store:    store,
		handler:  handler,
		dir:      dir,
		hostname: host,
	}
}

func (r *Runner) Status() Status {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.status
}

func (r *Runner) setStatus(fn func(*Status)) {
	r.mu.Lock()
	fn(&r.status)
	r.mu.Unlock()
}

func (r *Runner) Start(ctx context.Context) {
	r.runMu.Lock()
	r.parentCtx = ctx
	en, host := r.store.TailscaleConfig(true, r.hostname)
	r.hostname = host
	if !en {
		r.setStatus(func(s *Status) {
			s.Enabled = false
			s.State = "disabled"
			s.Hostname = host
			s.AuthURL = ""
			s.Error = ""
		})
		r.runMu.Unlock()
		return
	}
	r.startLocked()
	r.runMu.Unlock()
}

// Configure updates Tailscale enabled state and hostname at runtime.
func (r *Runner) Configure(enabled bool, hostname string) {
	r.runMu.Lock()
	defer r.runMu.Unlock()

	if hostname != "" {
		r.hostname = hostname
	}

	if r.runCancel != nil {
		r.runCancel()
		r.runCancel = nil
	}
	if r.doneCh != nil {
		select {
		case <-r.doneCh:
		case <-time.After(5 * time.Second):
		}
		r.doneCh = nil
	}

	if !enabled {
		r.setStatus(func(s *Status) {
			s.Enabled = false
			s.State = "disabled"
			s.Hostname = r.hostname
			s.AuthURL = ""
			s.Error = ""
		})
		return
	}

	r.setStatus(func(s *Status) {
		s.Enabled = true
		s.State = "starting"
		s.Hostname = r.hostname
		s.AuthURL = ""
		s.Error = ""
	})
	if r.parentCtx != nil && r.parentCtx.Err() == nil {
		r.startLocked()
	}
}

// Restart stops the current tsnet instance and starts a fresh one.
// If logout is true, it logs out and clears persisted Tailscale node state so a fresh login QR is shown.
func (r *Runner) Restart(logout bool) {
	r.runMu.Lock()
	defer r.runMu.Unlock()

	if logout {
		r.mu.RLock()
		srv := r.srv
		r.mu.RUnlock()
		if srv != nil {
			if lc, err := srv.LocalClient(); err == nil {
				lctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = lc.Logout(lctx)
				cancel()
			}
		}
	}

	if r.runCancel != nil {
		r.runCancel()
	}
	if r.doneCh != nil {
		select {
		case <-r.doneCh:
		case <-time.After(5 * time.Second):
		}
	}

	if logout {
		_ = os.RemoveAll(r.dir)
		empty := ""
		if isTSNetURL(r.store.PublicURL()) {
			_, _ = r.store.UpdateSettings(nil, nil, nil, &empty)
		}
	}

	r.setStatus(func(s *Status) {
		s.State = "starting"
		s.AuthURL = ""
		s.Error = ""
		if logout {
			s.PublicURL = ""
		}
	})

	if r.parentCtx != nil && r.parentCtx.Err() == nil {
		r.startLocked()
	}
}

func (r *Runner) startLocked() {
	ctx, cancel := context.WithCancel(r.parentCtx)
	done := make(chan struct{})
	r.runCancel = cancel
	r.doneCh = done
	go func() {
		defer close(done)
		r.run(ctx)
	}()
}

func (r *Runner) run(ctx context.Context) {
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		r.setStatus(func(s *Status) {
			s.State = "error"
			s.Error = fmt.Sprintf("mkdir tsnet dir: %v", err)
		})
		log.Printf("[tailscale] mkdir %s failed: %v", r.dir, err)
		return
	}

	s := &tsnet.Server{
		Hostname: r.hostname,
		Dir:      r.dir,
		Logf:     func(format string, args ...any) {},
		UserLogf: func(format string, args ...any) {
			log.Printf("[tailscale] "+format, args...)
		},
	}
	r.mu.Lock()
	r.srv = s
	r.mu.Unlock()
	defer s.Close()

	if err := s.Start(); err != nil {
		r.setStatus(func(st *Status) {
			st.State = "error"
			st.Error = err.Error()
		})
		log.Printf("[tailscale] start error: %v", err)
		return
	}

	lc, err := s.LocalClient()
	if err != nil {
		r.setStatus(func(st *Status) {
			st.State = "error"
			st.Error = err.Error()
		})
		log.Printf("[tailscale] local client error: %v", err)
		return
	}

	lastAuthURL := ""
	for {
		st, err := lc.Status(ctx)
		if err == nil && st != nil {
			if st.AuthURL != "" && st.AuthURL != lastAuthURL {
				lastAuthURL = st.AuthURL
				log.Printf("[tailscale] AUTH REQUIRED — open this link to add your TV to Tailscale: %s", st.AuthURL)
				r.setStatus(func(cur *Status) {
					cur.State = "needs_login"
					cur.AuthURL = st.AuthURL
					cur.Error = ""
				})
			}
			if st.BackendState == "Running" {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(1500 * time.Millisecond):
		}
	}

	var fqdn string
	for i := 0; i < 15; i++ {
		if domains := s.CertDomains(); len(domains) > 0 {
			fqdn = domains[0]
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(1 * time.Second):
		}
	}

	if fqdn != "" {
		pubURL := "https://" + fqdn
		log.Printf("[tailscale] Node online at %s", pubURL)
		r.setStatus(func(cur *Status) {
			cur.AuthURL = ""
			cur.PublicURL = pubURL
		})
		if r.store.PublicURL() == "" || isTSNetURL(r.store.PublicURL()) {
			_, _ = r.store.UpdateSettings(nil, nil, nil, &pubURL)
		}
	}

	ln, err := s.ListenFunnel("tcp", ":443")
	if err != nil {
		log.Printf("[tailscale] ListenFunnel failed (%v) — falling back to tailnet-only HTTPS.", err)
		r.setStatus(func(cur *Status) {
			cur.State = "running_tailnet_only"
			cur.Error = err.Error()
		})
		ln, err = s.ListenTLS("tcp", ":443")
		if err != nil {
			log.Printf("[tailscale] ListenTLS also failed: %v", err)
			r.setStatus(func(cur *Status) {
				cur.State = "error"
				cur.Error = err.Error()
			})
			return
		}
	} else {
		log.Printf("[tailscale] FUNNEL ACTIVE: https://%s/mcp", fqdn)
		r.setStatus(func(cur *Status) {
			cur.State = "running_funnel"
			cur.Error = ""
		})
	}

	httpSrv := &http.Server{
		Handler:           r.handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		_ = httpSrv.Close()
		_ = ln.Close()
	}()

	if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Printf("[tailscale] serve error: %v", err)
	}
}

func isTSNetURL(u string) bool {
	return len(u) > 8 && (u[len(u)-7:] == ".ts.net" || (len(u) > 8 && u[len(u)-8:] == ".ts.net/"))
}
