package remoteui

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"webos-mcp/internal/agent"
	"webos-mcp/internal/audit"
	"webos-mcp/internal/config"
	"webos-mcp/internal/input"
	"webos-mcp/internal/luna"
	"webos-mcp/internal/wol"
)

type OverlayController interface {
	BeginExternalOverlay(label string) (uint64, bool)
	UpdateExternalOverlay(seq uint64, label string)
	FinishExternalOverlay(seq uint64, text string, isErr bool)
	StatusAny() any
	PreviewOverlay()
}

type TailscaleController interface {
	StatusAny() any
	Restart(logout bool)
	Configure(enabled bool, hostname string)
}

type SleepController interface {
	StatusAny() any
	Cancel() bool
}

type Handler struct {
	store     *config.Store
	audit     *audit.Log
	agent     *agent.Runner
	pointer   *input.Pointer
	luna      *luna.Client
	overlay   OverlayController
	ts        TailscaleController
	sleep     SleepController
	mcpPort   int
	startedAt time.Time
}

func New(
	store *config.Store,
	auditLog *audit.Log,
	ag *agent.Runner,
	p *input.Pointer,
	l *luna.Client,
	ov OverlayController,
	ts TailscaleController,
	sl SleepController,
	mcpPort int,
) *Handler {
	return &Handler{
		store:     store,
		audit:     auditLog,
		agent:     ag,
		pointer:   p,
		luna:      l,
		overlay:   ov,
		ts:        ts,
		sleep:     sl,
		mcpPort:   mcpPort,
		startedAt: time.Now(),
	}
}

func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/remote", h.handlePage)
	mux.HandleFunc("/ask", h.handleAsk)
	mux.HandleFunc("/quick", h.handleQuick)

	// Full authenticated configuration API for /remote (accessible over LAN or Tailscale Funnel)
	mux.HandleFunc("/remote/api/status", h.handleStatus)
	mux.HandleFunc("/remote/api/settings", h.handleSettings)
	mux.HandleFunc("/remote/api/tailscale/retry", h.handleTSRetry)
	mux.HandleFunc("/remote/api/tailscale/logout", h.handleTSLogout)
	mux.HandleFunc("/remote/api/glossary/add", h.handleGlossaryAdd)
	mux.HandleFunc("/remote/api/glossary/remove", h.handleGlossaryRemove)
	mux.HandleFunc("/remote/api/pin/new", h.handleNewPIN)
	mux.HandleFunc("/remote/api/oauth/revoke", h.handleRevokeOAuth)
	mux.HandleFunc("/remote/api/token/rotate", h.handleRotateToken)
	mux.HandleFunc("/remote/api/voice/preview", h.handleVoicePreview)
	mux.HandleFunc("/remote/api/sleep/cancel", h.handleSleepCancel)
	mux.HandleFunc("/remote/api/wol/test", h.handleWoLTest)
	mux.HandleFunc("/remote/api/qr", h.handleQR)
}

func (h *Handler) auth(r *http.Request) (string, bool) {
	hdr := r.Header.Get("Authorization")
	tok := ""
	if strings.HasPrefix(hdr, "Bearer ") {
		tok = strings.TrimSpace(strings.TrimPrefix(hdr, "Bearer "))
	}
	if tok == "" {
		tok = strings.TrimSpace(r.URL.Query().Get("token"))
	}
	return h.store.ValidateBearer(tok)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (h *Handler) handleAsk(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	label, ok := h.auth(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if h.store.IsPaused() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "paused"})
		return
	}

	ct := r.Header.Get("Content-Type")
	var res *agent.Result
	var err error

	startOverlay := func(initial string) (uint64, bool, func(string)) {
		if h.overlay == nil {
			return 0, false, nil
		}
		seq, ok := h.overlay.BeginExternalOverlay(initial)
		if !ok {
			return 0, false, nil
		}
		return seq, true, func(lbl string) {
			h.overlay.UpdateExternalOverlay(seq, lbl)
		}
	}

	var ovSeq uint64
	var ovOK bool

	if strings.HasPrefix(ct, "audio/") {
		audio, rerr := io.ReadAll(io.LimitReader(r.Body, 8*1024*1024))
		if rerr != nil || len(audio) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "empty audio"})
			return
		}
		var onProg func(string)
		ovSeq, ovOK, onProg = startOverlay("Pensando...")
		res, err = h.agent.RunAudioWithProgress(r.Context(), label+"/voice", audio, ct, ovOK, onProg)
	} else {
		var req struct {
			Text        string `json:"text"`
			AudioBase64 string `json:"audio_base64"`
			MimeType    string `json:"mime_type"`
		}
		if derr := json.NewDecoder(io.LimitReader(r.Body, 10*1024*1024)).Decode(&req); derr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		if req.AudioBase64 != "" {
			audio, berr := base64.StdEncoding.DecodeString(req.AudioBase64)
			if berr != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid base64"})
				return
			}
			var onProg func(string)
			ovSeq, ovOK, onProg = startOverlay("Pensando...")
			res, err = h.agent.RunAudioWithProgress(r.Context(), label+"/voice", audio, req.MimeType, ovOK, onProg)
		} else if strings.TrimSpace(req.Text) != "" {
			var onProg func(string)
			ovSeq, ovOK, onProg = startOverlay("Pensando...")
			res, err = h.agent.RunTextWithProgress(r.Context(), label+"/ask", strings.TrimSpace(req.Text), ovOK, onProg)
		} else {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "text or audio_base64 required"})
			return
		}
	}

	if ovOK && h.overlay != nil {
		if err != nil {
			h.overlay.FinishExternalOverlay(ovSeq, "Erro: "+err.Error(), true)
		} else if res != nil {
			h.overlay.FinishExternalOverlay(ovSeq, res.Reply, false)
		}
	}

	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleQuick(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := h.auth(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var req struct {
		Button string `json:"button"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil || req.Button == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "button required"})
		return
	}
	if err := h.pointer.PressButton(r.Context(), req.Button); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (h *Handler) handleStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.auth(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	snap := h.store.Snapshot()
	ip := primaryLANIP()
	lanURL := fmt.Sprintf("http://%s:%d/mcp", ip, h.mcpPort)
	remoteLANURL := fmt.Sprintf("http://%s:%d/remote", ip, h.mcpPort)

	var pinInfo map[string]any
	if pin, ok := h.store.CurrentPIN(); ok {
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
	if h.ts != nil {
		tsInfo = h.ts.StatusAny()
	}
	var voiceInfo any
	if h.overlay != nil {
		voiceInfo = h.overlay.StatusAny()
	}
	var sleepInfo any
	if h.sleep != nil {
		sleepInfo = h.sleep.StatusAny()
	}
	wolMac, wolBcast := h.store.WoLConfig()
	wolInfo := map[string]any{"configured": wolMac != "", "mac": wolMac, "broadcast": wolBcast, "source": "config"}
	if wolMac == "" {
		if host, ok := wol.DiscoverMoonlightHost(""); ok {
			wolInfo = map[string]any{"configured": true, "mac": host.MAC, "hostname": host.Hostname, "broadcast": host.Broadcast, "source": "moonlight"}
		}
	}
	tsEnabled, tsHost := h.store.TailscaleConfig(true, "lg-tv")
	var auditLogs any = []any{}
	if h.audit != nil {
		auditLogs = h.audit.Recent(20)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"tv_ip":                ip,
		"lan_mcp_url":          lanURL,
		"lan_remote_url":       remoteLANURL,
		"public_url":           snap.PublicURL,
		"uptime_seconds":       int(time.Since(h.startedAt).Seconds()),
		"paused":               snap.Paused,
		"toast_on_action":      snap.ToastOnAction,
		"allow_power_off":      snap.AllowPowerOff,
		"ai_provider":          h.store.AIProvider(),
		"ai_model":             h.store.AIModel(),
		"google_key_set":       strings.TrimSpace(h.store.GeminiFlashAPIKey()) != "",
		"anthropic_key_set":    strings.TrimSpace(h.store.AnthropicAPIKey()) != "",
		"openai_key_set":       strings.TrimSpace(h.store.OpenAIAPIKey()) != "",
		"tailscale_enabled":    tsEnabled,
		"tailscale_hostname":   tsHost,
		"tailscale":            tsInfo,
		"magic_voice":          voiceInfo,
		"sleep_timer":          sleepInfo,
		"wol":                  wolInfo,
		"voice_glossary":       h.store.VoiceGlossary(),
		"pairing_pin":          pinInfo,
		"paired_clients":       paired,
		"audit_log":            auditLogs,
	})
}

func (h *Handler) handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := h.auth(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var req struct {
		Paused            *bool   `json:"paused"`
		ToastOnAction     *bool   `json:"toast_on_action"`
		AllowPowerOff     *bool   `json:"allow_power_off"`
		PublicURL         *string `json:"public_url"`
		AIProvider        *string `json:"ai_provider"`
		AIModel           *string `json:"ai_model"`
		GoogleAPIKey      *string `json:"google_api_key"`
		AnthropicAPIKey   *string `json:"anthropic_api_key"`
		OpenAIAPIKey      *string `json:"openai_api_key"`
		TailscaleEnabled  *bool   `json:"tailscale_enabled"`
		TailscaleHostname *string `json:"tailscale_hostname"`
		WoLMAC            *string `json:"wol_mac"`
		WoLBroadcast      *string `json:"wol_broadcast"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if req.AIProvider != nil || req.AIModel != nil || req.GoogleAPIKey != nil || req.AnthropicAPIKey != nil || req.OpenAIAPIKey != nil {
		if err := h.store.SetAIConfig(req.AIProvider, req.AIModel, req.GoogleAPIKey, req.AnthropicAPIKey, req.OpenAIAPIKey); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}
	if req.WoLMAC != nil || req.WoLBroadcast != nil {
		if err := h.store.SetWoLConfig(req.WoLMAC, req.WoLBroadcast); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}
	if req.TailscaleEnabled != nil || req.TailscaleHostname != nil {
		if err := h.store.SetTailscaleConfig(req.TailscaleEnabled, req.TailscaleHostname); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if h.ts != nil {
			en, host := h.store.TailscaleConfig(true, "lg-tv")
			go h.ts.Configure(en, host)
		}
	}
	if req.Paused != nil || req.ToastOnAction != nil || req.AllowPowerOff != nil || req.PublicURL != nil {
		if _, err := h.store.UpdateSettings(req.Paused, req.ToastOnAction, req.AllowPowerOff, req.PublicURL); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"ai_provider": h.store.AIProvider(),
		"ai_model":    h.store.AIModel(),
	})
}

func (h *Handler) handleTSRetry(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := h.auth(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if h.ts != nil {
		go h.ts.Restart(false)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (h *Handler) handleTSLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := h.auth(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if h.ts != nil {
		go h.ts.Restart(true)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (h *Handler) handleGlossaryAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := h.auth(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var req struct {
		Term  string `json:"term"`
		Alias string `json:"alias"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil || strings.TrimSpace(req.Term) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "term required"})
		return
	}
	saved, err := h.store.AddGlossaryTerm(req.Term, req.Alias)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "saved": saved, "voice_glossary": h.store.VoiceGlossary()})
}

func (h *Handler) handleGlossaryRemove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := h.auth(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var req struct {
		Term string `json:"term"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil || strings.TrimSpace(req.Term) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "term required"})
		return
	}
	removed, err := h.store.RemoveGlossaryTerm(req.Term)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": removed, "voice_glossary": h.store.VoiceGlossary()})
}

func (h *Handler) handleNewPIN(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := h.auth(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	pin, err := h.store.GeneratePIN(5 * time.Minute)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	formatted := pin.Code[:3] + "-" + pin.Code[3:]
	go func(code string) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = h.luna.ShowToast(ctx, "MCP Pairing PIN: "+code)
	}(formatted)
	writeJSON(w, http.StatusOK, map[string]any{"code": formatted, "expires_in": 300})
}

func (h *Handler) handleRevokeOAuth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := h.auth(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var req struct {
		ClientID string `json:"client_id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil || req.ClientID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "client_id required"})
		return
	}
	if err := h.store.RevokeOAuthToken(req.ClientID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}

func (h *Handler) handleRotateToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := h.auth(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	tok, err := h.store.RotateStaticToken()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"static_token": tok})
}

func (h *Handler) handleVoicePreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := h.auth(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if h.overlay != nil {
		h.overlay.PreviewOverlay()
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (h *Handler) handleSleepCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := h.auth(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	cancelled := false
	if h.sleep != nil {
		cancelled = h.sleep.Cancel()
	}
	writeJSON(w, http.StatusOK, map[string]bool{"cancelled": cancelled})
}

func (h *Handler) handleWoLTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := h.auth(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	mac, bcast := h.store.WoLConfig()
	if mac == "" {
		if host, ok := wol.DiscoverMoonlightHost(""); ok {
			mac = host.MAC
			if bcast == "" {
				bcast = host.Broadcast
			}
		}
	}
	if mac == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "nenhum MAC configurado ou encontrado no Moonlight"})
		return
	}
	if err := wol.Send(mac, bcast); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mac": mac, "broadcast": bcast})
}

func (h *Handler) handleQR(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.auth(r); !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	text := r.URL.Query().Get("text")
	if text == "" || len(text) > 512 {
		http.Error(w, "invalid text", http.StatusBadRequest)
		return
	}
	png, err := qrcode.Encode(text, qrcode.Medium, 240)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=120")
	_, _ = w.Write(png)
}

func (h *Handler) handlePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(remoteHTML))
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
