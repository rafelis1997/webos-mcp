package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"webos-mcp/internal/admin"
	"webos-mcp/internal/agent"
	"webos-mcp/internal/audit"
	"webos-mcp/internal/cdp"
	"webos-mcp/internal/config"
	"webos-mcp/internal/input"
	"webos-mcp/internal/luna"
	"webos-mcp/internal/mcpserver"
	"webos-mcp/internal/navigator"
	"webos-mcp/internal/oauth"
	"webos-mcp/internal/remoteui"
	"webos-mcp/internal/timer"
	"webos-mcp/internal/tsfunnel"
	"webos-mcp/internal/voice"
)

type tsAdapter struct {
	r *tsfunnel.Runner
}

func (a tsAdapter) StatusAny() any                       { return a.r.Status() }
func (a tsAdapter) Restart(logout bool)                  { a.r.Restart(logout) }
func (a tsAdapter) Configure(enabled bool, host string)  { a.r.Configure(enabled, host) }

type voiceAdapter struct {
	w *voice.MagicWatcher
}

func (a voiceAdapter) StatusAny() any                                { return a.w.Status() }
func (a voiceAdapter) ServeSSE(w http.ResponseWriter, r *http.Request)     { a.w.UIHub().ServeSSE(w, r) }
func (a voiceAdapter) ServeUIState(w http.ResponseWriter, r *http.Request) { a.w.UIHub().ServeState(w, r) }
func (a voiceAdapter) PreviewOverlay()                               { a.w.PreviewOverlay() }
func (a voiceAdapter) DismissOverlay()                               { a.w.DismissOverlay() }

type sleepAdapter struct {
	m *timer.SleepManager
}

func (a sleepAdapter) StatusAny() any { return a.m.Status() }
func (a sleepAdapter) Cancel() bool   { return a.m.Cancel() }

type remoteOverlayAdapter struct {
	w *voice.MagicWatcher
}

func (a remoteOverlayAdapter) BeginExternalOverlay(label string) (uint64, bool) {
	return a.w.BeginExternalOverlay(label)
}
func (a remoteOverlayAdapter) UpdateExternalOverlay(seq uint64, label string) {
	a.w.UpdateExternalOverlay(seq, label)
}
func (a remoteOverlayAdapter) FinishExternalOverlay(seq uint64, text string, isErr bool) {
	a.w.FinishExternalOverlay(seq, text, isErr)
}
func (a remoteOverlayAdapter) StatusAny() any  { return a.w.Status() }
func (a remoteOverlayAdapter) PreviewOverlay() { a.w.PreviewOverlay() }

func main() {
	listenAddr := flag.String("listen", ":8765", "MCP + OAuth HTTP listen address")
	adminAddr := flag.String("admin", "127.0.0.1:8766", "Localhost-only admin API for TV companion app")
	configPath := flag.String("config", "/var/lib/webos-mcp/config.json", "Path to persistent config JSON")
	enableTS := flag.Bool("tailscale", true, "Enable embedded Tailscale Funnel HTTPS server")
	tsHostname := flag.String("ts-hostname", "lg-tv", "Tailscale MagicDNS hostname for the TV")
	tsDir := flag.String("ts-dir", "/var/lib/webos-mcp/tsnet", "Tailscale state directory")
	enableMagicVoice := flag.Bool("magic-voice", true, "Bind Magic Remote Alexa button to on-TV Gemini voice agent")
	magicGrab := flag.Bool("magic-grab", false, "Intercept Alexa key via evdev grab + uinput passthrough")
	flag.Parse()

	store, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	auditLog := audit.New(100)
	lunaClient := luna.New()
	pointer := input.NewPointer(lunaClient)
	cdpClient := cdp.New()
	navRunner := navigator.New(lunaClient, pointer, cdpClient)
	sleepMgr := timer.NewSleepManager(lunaClient)
	flashAgent := agent.New(store, auditLog, lunaClient, pointer, cdpClient, navRunner, sleepMgr)
	oauthSrv := oauth.New(store, lunaClient)
	mcpSvc := mcpserver.New(store, auditLog, lunaClient, pointer, oauthSrv)

	rootCtx, rootCancel := context.WithCancel(context.Background())
	defer rootCancel()

	var voiceCtrl admin.VoiceStatusProvider
	var overlayCtrl remoteui.OverlayController
	if *enableMagicVoice {
		uiHub := voice.NewUIHub()
		mw := voice.NewMagicWatcher(store, lunaClient, flashAgent, uiHub, *magicGrab)
		go mw.Run(rootCtx)
		voiceCtrl = voiceAdapter{w: mw}
		overlayCtrl = remoteOverlayAdapter{w: mw}
	}

	mcpPort := parsePort(*listenAddr, 8765)
	publicMux := http.NewServeMux()

	var tsCtrl admin.TailscaleController
	var remoteTS remoteui.TailscaleController
	if *enableTS {
		tsRunner := tsfunnel.New(*tsHostname, *tsDir, store, publicMux)
		go tsRunner.Start(rootCtx)
		ad := tsAdapter{r: tsRunner}
		tsCtrl = ad
		remoteTS = ad
	}

	slAd := sleepAdapter{m: sleepMgr}
	remoteUI := remoteui.New(store, auditLog, flashAgent, pointer, lunaClient, overlayCtrl, remoteTS, slAd, mcpPort)

	publicMux.Handle("/mcp", mcpSvc.Handler())
	oauthSrv.RegisterRoutes(publicMux)
	remoteUI.RegisterRoutes(publicMux)
	publicMux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"ok":true,"paused":%v}`, store.IsPaused())
	})

	adminSrv := admin.New(store, auditLog, lunaClient, mcpPort, tsCtrl, voiceCtrl, slAd)

	mainHTTP := &http.Server{
		Addr:              *listenAddr,
		Handler:           publicMux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	adminHTTP := &http.Server{
		Addr:              *adminAddr,
		Handler:           adminSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("webos-mcp listening on %s (/mcp + OAuth 2.1)", *listenAddr)
		if err := mainHTTP.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("main server error: %v", err)
		}
	}()

	go func() {
		log.Printf("webos-mcp admin API listening on http://%s", *adminAddr)
		if err := adminHTTP.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("admin server error: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	sig := <-sigCh
	log.Printf("received %s, shutting down...", sig)
	rootCancel()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = mainHTTP.Shutdown(ctx)
	_ = adminHTTP.Shutdown(ctx)
}

func parsePort(addr string, fallback int) int {
	idx := strings.LastIndex(addr, ":")
	if idx < 0 {
		return fallback
	}
	p, err := strconv.Atoi(addr[idx+1:])
	if err != nil || p <= 0 {
		return fallback
	}
	return p
}
