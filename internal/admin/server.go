package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"webos-mcp/internal/audit"
	"webos-mcp/internal/config"
	"webos-mcp/internal/luna"
	"webos-mcp/internal/wol"
)

type TailscaleController interface {
	StatusAny() any
	Restart(logout bool)
	Configure(enabled bool, hostname string)
}

type SleepStatusProvider interface {
	StatusAny() any
	Cancel() bool
}

type VoiceStatusProvider interface {
	StatusAny() any
	ServeSSE(w http.ResponseWriter, r *http.Request)
	ServeUIState(w http.ResponseWriter, r *http.Request)
	PreviewOverlay()
	DismissOverlay()
}

type Server struct {
	store     *config.Store
	audit     *audit.Log
	luna      *luna.Client
	mcpPort   int
	startedAt time.Time
	ts        TailscaleController
	voice     VoiceStatusProvider
	sleep     SleepStatusProvider
}

func New(store *config.Store, auditLog *audit.Log, l *luna.Client, mcpPort int, ts TailscaleController, v VoiceStatusProvider, sl SleepStatusProvider) *Server {
	return &Server{
		store:     store,
		audit:     auditLog,
		luna:      l,
		mcpPort:   mcpPort,
		startedAt: time.Now(),
		ts:        ts,
		voice:     v,
		sleep:     sl,
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/settings", s.handleSettings)
	mux.HandleFunc("/api/token/rotate", s.handleRotateToken)
	mux.HandleFunc("/api/pin/new", s.handleNewPIN)
	mux.HandleFunc("/api/oauth/revoke", s.handleRevokeOAuth)
	mux.HandleFunc("/api/test-toast", s.handleTestToast)
	mux.HandleFunc("/api/qr", s.handleQR)
	mux.HandleFunc("/api/tailscale/retry", s.handleTSRetry)
	mux.HandleFunc("/api/tailscale/logout", s.handleTSLogout)
	mux.HandleFunc("/api/voice/events", s.handleVoiceSSE)
	mux.HandleFunc("/api/voice/ui", s.handleVoiceUI)
	mux.HandleFunc("/api/voice/preview", s.handleVoicePreview)
	mux.HandleFunc("/api/voice/dismiss", s.handleVoiceDismiss)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	snap := s.store.Snapshot()
	ip := primaryLANIP()
	lanURL := fmt.Sprintf("http://%s:%d/mcp", ip, s.mcpPort)

	var pinInfo map[string]any
	if pin, ok := s.store.CurrentPIN(); ok {
		pinInfo = map[string]any{
			"code":       pin.Code[:3] + "-" + pin.Code[3:],
			"expires_in": int(time.Until(pin.ExpiresAt).Seconds()),
		}
	}

	paired := make([]map[string]any, 0, len(snap.OAuthTokens))
	for _, t := range snap.OAuthTokens {
		paired = append(paired, map[string]any{
			"client_id":   t.ClientID,
			"client_name": t.ClientName,
			"created_at":  t.CreatedAt,
			"expires_at":  t.ExpiresAt,
		})
	}

	var tsInfo any
	if s.ts != nil {
		tsInfo = s.ts.StatusAny()
	}
	var voiceInfo any
	if s.voice != nil {
		voiceInfo = s.voice.StatusAny()
	}
	var sleepInfo any
	if s.sleep != nil {
		sleepInfo = s.sleep.StatusAny()
	}
	wolMac, wolBcast := s.store.WoLConfig()
	wolInfo := map[string]any{"configured": wolMac != "", "mac": wolMac, "broadcast": wolBcast, "source": "config"}
	if wolMac == "" {
		if h, ok := wol.DiscoverMoonlightHost(""); ok {
			wolInfo = map[string]any{"configured": true, "mac": h.MAC, "hostname": h.Hostname, "broadcast": h.Broadcast, "source": "moonlight"}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"tv_ip":                   ip,
		"lan_mcp_url":             lanURL,
		"public_url":              snap.PublicURL,
		"tailscale":               tsInfo,
		"magic_voice":             voiceInfo,
		"sleep_timer":             sleepInfo,
		"wol":                     wolInfo,
		"ai_provider":             s.store.AIProvider(),
		"ai_model":                s.store.AIModel(),
		"gemini_configured":       s.store.GeminiAPIKey() != "",
		"gemini_flash_configured": s.store.GeminiFlashAPIKey() != "",
		"anthropic_configured":    s.store.AnthropicAPIKey() != "",
		"openai_configured":       s.store.OpenAIAPIKey() != "",
		"voice_glossary":          s.store.VoiceGlossary(),
		"static_token":            snap.StaticToken,
		"paused":                  snap.Paused,
		"toast_on_action":         snap.ToastOnAction,
		"allow_power_off":         snap.AllowPowerOff,
		"uptime_seconds":          int(time.Since(s.startedAt).Seconds()),
		"pairing_pin":             pinInfo,
		"paired_clients":          paired,
		"audit_log":               s.audit.Recent(30),
	})
}

func (s *Server) handleQR(w http.ResponseWriter, r *http.Request) {
	text := r.URL.Query().Get("text")
	if text == "" || len(text) > 512 {
		http.Error(w, "invalid text", http.StatusBadRequest)
		return
	}
	png, err := qrcode.Encode(text, qrcode.Medium, 260)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(png)
}

func (s *Server) handleTSRetry(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.ts != nil {
		go s.ts.Restart(false)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleTSLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.ts != nil {
		go s.ts.Restart(true)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleVoiceSSE(w http.ResponseWriter, r *http.Request) {
	if s.voice == nil {
		http.Error(w, "voice ui unavailable", http.StatusServiceUnavailable)
		return
	}
	s.voice.ServeSSE(w, r)
}

func (s *Server) handleVoiceUI(w http.ResponseWriter, r *http.Request) {
	if s.voice == nil {
		writeJSON(w, http.StatusOK, map[string]any{"state": "idle"})
		return
	}
	s.voice.ServeUIState(w, r)
}

func (s *Server) handleVoicePreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.voice != nil {
		s.voice.PreviewOverlay()
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleVoiceDismiss(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.voice != nil {
		s.voice.DismissOverlay()
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Paused            *bool   `json:"paused"`
		ToastOnAction     *bool   `json:"toast_on_action"`
		AllowPowerOff     *bool   `json:"allow_power_off"`
		PublicURL         *string `json:"public_url"`
		AIProvider        *string `json:"ai_provider"`
		AIModel           *string `json:"ai_model"`
		GeminiAPIKey      *string `json:"gemini_api_key"`
		GeminiFlashAPIKey *string `json:"gemini_flash_api_key"`
		AnthropicAPIKey   *string `json:"anthropic_api_key"`
		OpenAIAPIKey      *string `json:"openai_api_key"`
		TailscaleEnabled  *bool   `json:"tailscale_enabled"`
		TailscaleHostname *string `json:"tailscale_hostname"`
		WoLMAC            *string `json:"wol_mac"`
		WoLBroadcast      *string `json:"wol_broadcast"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if req.GeminiAPIKey != nil {
		if err := s.store.SetGeminiAPIKey(*req.GeminiAPIKey); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if req.AIProvider != nil || req.AIModel != nil || req.GeminiFlashAPIKey != nil || req.AnthropicAPIKey != nil || req.OpenAIAPIKey != nil {
		if err := s.store.SetAIConfig(req.AIProvider, req.AIModel, req.GeminiFlashAPIKey, req.AnthropicAPIKey, req.OpenAIAPIKey); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if req.TailscaleEnabled != nil || req.TailscaleHostname != nil {
		if err := s.store.SetTailscaleConfig(req.TailscaleEnabled, req.TailscaleHostname); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if s.ts != nil {
			en, host := s.store.TailscaleConfig(true, "lg-tv")
			go s.ts.Configure(en, host)
		}
	}
	if req.WoLMAC != nil || req.WoLBroadcast != nil {
		if err := s.store.SetWoLConfig(req.WoLMAC, req.WoLBroadcast); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	updated, err := s.store.UpdateSettings(req.Paused, req.ToastOnAction, req.AllowPowerOff, req.PublicURL)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"paused":          updated.Paused,
		"toast_on_action": updated.ToastOnAction,
		"allow_power_off": updated.AllowPowerOff,
		"public_url":      updated.PublicURL,
	})
}

func (s *Server) handleRotateToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	tok, err := s.store.RotateStaticToken()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"static_token": tok})
}

func (s *Server) handleNewPIN(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	pin, err := s.store.GeneratePIN(5 * time.Minute)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	formatted := pin.Code[:3] + "-" + pin.Code[3:]
	go func(code string) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = s.luna.ShowToast(ctx, "MCP Pairing PIN: "+code)
	}(formatted)
	writeJSON(w, http.StatusOK, map[string]any{
		"code":       formatted,
		"expires_in": 300,
	})
}

func (s *Server) handleRevokeOAuth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ClientID string `json:"client_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ClientID == "" {
		http.Error(w, "client_id required", http.StatusBadRequest)
		return
	}
	if err := s.store.RevokeOAuthToken(req.ClientID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}

func (s *Server) handleTestToast(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	_, err := s.luna.ShowToast(ctx, "webOS MCP Server is active!")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func primaryLANIP() string {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err == nil {
		defer conn.Close()
		if addr, ok := conn.LocalAddr().(*net.UDPAddr); ok {
			return addr.IP.String()
		}
	}
	ifaces, err := net.Interfaces()
	if err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, _ := iface.Addrs()
			for _, a := range addrs {
				if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.To4() != nil {
					return ipnet.IP.String()
				}
			}
		}
	}
	return "127.0.0.1"
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
