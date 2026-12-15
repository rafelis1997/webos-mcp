package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"webos-mcp/internal/audit"
	"webos-mcp/internal/capture"
	"webos-mcp/internal/cdp"
	"webos-mcp/internal/config"
	"webos-mcp/internal/input"
	"webos-mcp/internal/luna"
	"webos-mcp/internal/navigator"
	"webos-mcp/internal/oauth"
)

type ctxKey string

const clientCtxKey ctxKey = "mcp_client_label"

type Service struct {
	store   *config.Store
	audit   *audit.Log
	luna    *luna.Client
	pointer *input.Pointer
	cdp     *cdp.Client
	nav     *navigator.Runner
	oauth   *oauth.Server
	server  *mcp.Server
}

func New(store *config.Store, auditLog *audit.Log, l *luna.Client, p *input.Pointer, oa *oauth.Server) *Service {
	cdpClient := cdp.New()
	svc := &Service{
		store:   store,
		audit:   auditLog,
		luna:    l,
		pointer: p,
		cdp:     cdpClient,
		nav:     navigator.New(l, p, cdpClient),
		oauth:   oa,
	}

	s := mcp.NewServer(&mcp.Implementation{
		Name:    "webos-tv",
		Version: "0.2.1",
	}, &mcp.ServerOptions{
		Instructions: "LG webOS TV MCP server. Follow these rules for fast execution:\n" +
			"1. For deep-link apps (YouTube, Netflix, Prime Video, Disney+, HBO Max, Browser, LG Channels), ALWAYS use `open_content`, `open_youtube`, or `open_url` in ONE call. `navigate_tv` is disabled for deep-link apps.\n" +
			"2. For non-deeplink apps (Twitch, Stremio, Crunchyroll, etc.) and any multi-step UI goal inside them, ALWAYS call `navigate_tv` FIRST in ONE single call (runs an on-TV Gemini Decision 1 loop at ~300ms/step).\n" +
			"3. On web apps (Twitch, Stremio, Crunchyroll, etc.), if you need manual inspection use `read_screen_text` + `click_element` instead of `take_screenshot` + `press_button`.\n" +
			"4. Only fall back to low-level `take_screenshot` / `press_button` if `navigate_tv` reports achieved=false or for simple playback/remote controls.\n" +
			"5. If ANY app shows a profile selection screen ('Quem está assistindo?' / 'Who's watching?'), ALWAYS automatically select the FIRST profile immediately without asking the user.",
	})

	svc.registerResources(s)
	svc.registerTools(s)
	svc.server = s
	return svc
}

func (svc *Service) Handler() http.Handler {
	base := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return svc.server
	}, &mcp.StreamableHTTPOptions{
		Stateless:                  true,
		DisableLocalhostProtection: true,
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Allow CORS preflight for web MCP clients
		if r.Method == http.MethodOptions {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Accept, Mcp-Session-Id, MCP-Protocol-Version")
			w.WriteHeader(http.StatusNoContent)
			return
		}

		// Authenticate via static Bearer token OR OAuth 2.1 access token
		authHeader := r.Header.Get("Authorization")
		token := ""
		if strings.HasPrefix(authHeader, "Bearer ") {
			token = strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
		}
		clientLabel, ok := svc.store.ValidateBearer(token)
		if !ok {
			w.Header().Set("WWW-Authenticate", svc.oauth.ResourceMetadataHeader(r))
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}

		if svc.store.IsPaused() {
			http.Error(w, `{"error":"mcp_paused_on_tv"}`, http.StatusServiceUnavailable)
			return
		}

		ctx := context.WithValue(r.Context(), clientCtxKey, clientLabel)
		base.ServeHTTP(w, r.WithContext(ctx))
	})
}

func clientFromCtx(ctx context.Context) string {
	if v, ok := ctx.Value(clientCtxKey).(string); ok && v != "" {
		return v
	}
	return "unknown"
}

func (svc *Service) record(ctx context.Context, tool, summary string, start time.Time, err error, notifyToast bool) {
	entry := audit.Entry{
		Client:     clientFromCtx(ctx),
		Tool:       tool,
		Summary:    summary,
		OK:         err == nil,
		DurationMs: time.Since(start).Milliseconds(),
	}
	if err != nil {
		entry.Error = err.Error()
	}
	svc.audit.Add(entry)

	if err == nil && notifyToast && svc.store.ToastOnAction() {
		msg := fmt.Sprintf("Agent: %s", summary)
		if summary == "" {
			msg = fmt.Sprintf("Agent: %s", tool)
		}
		go func(m string) {
			tctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, _ = svc.luna.ShowToast(tctx, m)
		}(msg)
	}
}

func (svc *Service) buildState(ctx context.Context) map[string]any {
	state := map[string]any{
		"timestamp": time.Now().UTC().Format(time.RFC3339),
	}
	if fg, err := svc.luna.GetForegroundApp(ctx); err == nil {
		state["foreground_app"] = fg["appId"]
		state["app_category"] = fg["appCategory"]
	}
	if vol, err := svc.luna.GetVolume(ctx); err == nil {
		state["volume"] = vol["volume"]
		state["muted"] = vol["muteStatus"]
		state["audio_scenario"] = vol["scenario"]
	}
	if pwr, err := svc.luna.GetPowerState(ctx); err == nil {
		state["power_state"] = pwr["state"]
	}
	return state
}

func (svc *Service) listCleanApps(ctx context.Context) ([]map[string]any, error) {
	raw, err := svc.luna.ListApps(ctx)
	if err == nil {
		if items, ok := raw["apps"].([]any); ok {
			apps := make([]map[string]any, 0, len(items))
			for _, item := range items {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				vis, _ := m["visible"].(bool)
				dl, _ := m["deeplinkingParams"].(string)
				if !vis && dl == "" {
					continue
				}
				entry := map[string]any{
					"id":    m["id"],
					"title": m["title"],
					"type":  m["type"],
				}
				if dl != "" && dl != "{}" {
					entry["deeplink"] = dl
				}
				apps = append(apps, entry)
			}
			return apps, nil
		}
	}

	// Fallback to listLaunchPoints
	raw, err = svc.luna.ListLaunchPoints(ctx)
	if err != nil {
		return nil, err
	}
	lps, _ := raw["launchPoints"].([]any)
	apps := make([]map[string]any, 0, len(lps))
	for _, item := range lps {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if hidden, _ := m["hidden"].(bool); hidden {
			continue
		}
		apps = append(apps, map[string]any{
			"id":    m["id"],
			"title": m["title"],
		})
	}
	return apps, nil
}

func (svc *Service) listCleanInputs(ctx context.Context) ([]map[string]any, error) {
	raw, err := svc.luna.GetInputs(ctx)
	if err != nil {
		return nil, err
	}
	devs, _ := raw["devices"].([]any)
	inputs := make([]map[string]any, 0, len(devs))
	for _, item := range devs {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		inputs = append(inputs, map[string]any{
			"id":        m["id"],
			"app_id":    m["appId"],
			"label":     m["label"],
			"connected": m["connected"],
			"plugged":   m["hdmiPlugIn"],
			"signal":    m["hdmiSignalExist"],
			"active":    m["activate"],
		})
	}
	return inputs, nil
}

func (svc *Service) registerResources(s *mcp.Server) {
	s.AddResource(&mcp.Resource{
		URI:         "tv://state",
		Name:        "TV State",
		Description: "Current LG webOS TV power state, foreground app, and volume/mute status.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		b, _ := json.MarshalIndent(svc.buildState(ctx), "", "  ")
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{{
				URI:      req.Params.URI,
				MIMEType: "application/json",
				Text:     string(b),
			}},
		}, nil
	})

	s.AddResource(&mcp.Resource{
		URI:         "tv://apps",
		Name:        "Installed Apps",
		Description: "Visible apps installed on the TV with their webOS app IDs.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		apps, err := svc.listCleanApps(ctx)
		if err != nil {
			return nil, err
		}
		b, _ := json.MarshalIndent(apps, "", "  ")
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{{
				URI:      req.Params.URI,
				MIMEType: "application/json",
				Text:     string(b),
			}},
		}, nil
	})

	s.AddResource(&mcp.Resource{
		URI:         "tv://inputs",
		Name:        "External Inputs",
		Description: "HDMI and external inputs on the TV with labels and connection state.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		inputs, err := svc.listCleanInputs(ctx)
		if err != nil {
			return nil, err
		}
		b, _ := json.MarshalIndent(inputs, "", "  ")
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{{
				URI:      req.Params.URI,
				MIMEType: "application/json",
				Text:     string(b),
			}},
		}, nil
	})
}

type emptyArgs struct{}

type launchAppArgs struct {
	AppID             string         `json:"app_id" jsonschema:"webOS application ID, e.g. youtube.leanback.v4, netflix, tv.twitch.tv.starshot.lg, com.webos.app.hdmi2"`
	Params            map[string]any `json:"params,omitempty" jsonschema:"Optional launch parameters passed to the app"`
	IncludeScreenshot bool           `json:"include_screenshot,omitempty" jsonschema:"If true, wait for the app to load and include a screenshot in this response to avoid an extra round-trip"`
	WaitMs            int            `json:"wait_ms,omitempty" jsonschema:"Milliseconds to wait before screenshot when include_screenshot is true (default 1500, max 5000)"`
}

type openYouTubeArgs struct {
	VideoID           string `json:"video_id,omitempty" jsonschema:"YouTube 11-char video ID (e.g. dQw4w9WgXcQ) to play immediately"`
	URL               string `json:"url,omitempty" jsonschema:"YouTube video, shorts, live, playlist, or @handle URL (do NOT pass /channel/UC... IDs; pass query with the channel name instead)"`
	Query             string `json:"query,omitempty" jsonschema:"Search query or channel name to open directly in YouTube TV search results (e.g. 'Aqueles Caras')"`
	IncludeScreenshot bool   `json:"include_screenshot,omitempty" jsonschema:"If true, wait for YouTube to load and include a screenshot in this response"`
	WaitMs            int    `json:"wait_ms,omitempty" jsonschema:"Milliseconds to wait before screenshot (default 2000, max 5000)"`
}

type openURLArgs struct {
	URL string `json:"url" jsonschema:"HTTP or HTTPS URL to open directly in the LG webOS TV browser"`
}

type openContentArgs struct {
	App               string `json:"app" jsonschema:"App alias or ID: youtube, netflix, prime, disney, hbomax, stremio, browser, or full webOS app ID"`
	Target            string `json:"target" jsonschema:"Content URL, title/video ID, or search query (YouTube). Examples: Netflix numeric ID '80057281' or URL; Prime Video URL/ASIN; Disney+ URL; HBO Max URL; YouTube URL/video ID/search"`
	IncludeScreenshot bool   `json:"include_screenshot,omitempty" jsonschema:"If true, wait for the content to open and include a screenshot in this response"`
	WaitMs            int    `json:"wait_ms,omitempty" jsonschema:"Milliseconds to wait before screenshot (default 2000, max 5000)"`
}

type closeAppArgs struct {
	AppID string `json:"app_id" jsonschema:"webOS application ID to close"`
}

type switchInputArgs struct {
	Input string `json:"input" jsonschema:"Input ID (HDMI_1, HDMI_2, HDMI_3), app ID (com.webos.app.hdmi2), or label substring (e.g. PS5)"`
}

type setVolumeArgs struct {
	Volume int `json:"volume" jsonschema:"Target volume level from 0 to 100"`
}

type setMuteArgs struct {
	Muted bool `json:"muted" jsonschema:"true to mute, false to unmute"`
}

type pressButtonArgs struct {
	Button            string   `json:"button,omitempty" jsonschema:"Single remote button name: UP, DOWN, LEFT, RIGHT, ENTER, BACK, HOME, MENU, EXIT, PLAY, PAUSE, STOP, REWIND, FASTFORWARD, VOLUMEUP, VOLUMEDOWN, MUTE, CHANNELUP, CHANNELDOWN, INFO, 0-9"`
	Count             int      `json:"count,omitempty" jsonschema:"Number of times to press button (1-10, default 1)"`
	Sequence          []string `json:"sequence,omitempty" jsonschema:"List of buttons to press in order in a single call (e.g. ['DOWN','DOWN','RIGHT','ENTER']), max 15 buttons. Prefer this over multiple press_button calls!"`
	IncludeScreenshot bool     `json:"include_screenshot,omitempty" jsonschema:"If true, wait briefly after pressing and include a screenshot in this same response (much faster than calling take_screenshot separately!)"`
	WaitMs            int      `json:"wait_ms,omitempty" jsonschema:"Milliseconds to wait after pressing before screenshot (default 600, max 4000)"`
}

type typeTextArgs struct {
	Text              string `json:"text" jsonschema:"Text to type into the currently focused on-screen input field"`
	Replace           bool   `json:"replace,omitempty" jsonschema:"If true, replace existing text instead of appending"`
	Submit            bool   `json:"submit,omitempty" jsonschema:"If true, press Enter/Search after typing"`
	IncludeScreenshot bool   `json:"include_screenshot,omitempty" jsonschema:"If true, include a screenshot after typing to verify results in one round-trip"`
	WaitMs            int    `json:"wait_ms,omitempty" jsonschema:"Milliseconds to wait before screenshot (default 800, max 4000)"`
}

type screenshotArgs struct {
	MaxWidth int `json:"max_width,omitempty" jsonschema:"Max image width in pixels (default 960 for fast response, max 1920)"`
}

type readScreenTextArgs struct {
	AppID string `json:"app_id,omitempty" jsonschema:"Optional webOS app ID to inspect (defaults to the current foreground app)"`
}

type clickElementArgs struct {
	Text              string `json:"text" jsonschema:"Visible text or aria-label substring of the element to click (case-insensitive, e.g. 'alanzoka', 'Search', 'Play')"`
	MatchIndex        int    `json:"match_index,omitempty" jsonschema:"0-based match index if multiple elements match (default 0)"`
	IncludeScreenText bool   `json:"include_screen_text,omitempty" jsonschema:"If true, wait briefly after clicking and include the updated read_screen_text snapshot in the same response"`
	WaitMs            int    `json:"wait_ms,omitempty" jsonschema:"Milliseconds to wait after click before reading updated screen text (default 700, max 4000)"`
}

type navigateTVArgs struct {
	Goal       string `json:"goal" jsonschema:"Clear description of what you want to reach or play on the TV, e.g. 'open Alanzoka live stream on Twitch' or 'show chat on Twitch'"`
	AppID      string `json:"app_id,omitempty" jsonschema:"Optional webOS app ID to launch first if not already open (e.g. tv.twitch.tv.starshot.lg, io.strem.tv, netflix, com.crunchyroll.webapp)"`
	SearchText string `json:"search_text,omitempty" jsonschema:"Optional search query to type if a search input is encountered (e.g. 'alanzoka')"`
	MaxSteps   int    `json:"max_steps,omitempty" jsonschema:"Maximum autonomous navigation steps (default 8, max 12)"`
}

type getSettingsArgs struct {
	Category string   `json:"category" jsonschema:"Settings category: picture, sound, option, time, network, etc."`
	Keys     []string `json:"keys" jsonschema:"Setting keys to read, e.g. [brightness, backlight, pictureMode]"`
}

type setSettingsArgs struct {
	Category string         `json:"category" jsonschema:"Settings category: picture, sound, option, time"`
	Settings map[string]any `json:"settings" jsonschema:"Key-value map of settings to update"`
}

type showToastArgs struct {
	Message string `json:"message" jsonschema:"Short notification text to display on the TV screen"`
}

type powerControlArgs struct {
	Action string `json:"action" jsonschema:"Action to perform: screen_off, screen_on, or power_off"`
}

func textResult(v any) *mcp.CallToolResult {
	b, _ := json.MarshalIndent(v, "", "  ")
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(b)}},
	}
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// formatYouTubeContentTarget converts a video ID, URL, or search query into the raw
// query-param format expected by webOS Cobalt youtube.leanback.v4 (e.g. "v=<id>", "q=<query>", "list=<id>").
func formatYouTubeContentTarget(videoID, rawURL, query string) (string, error) {
	if id := strings.TrimSpace(videoID); id != "" {
		return "v=" + id, nil
	}
	if q := strings.TrimSpace(query); q != "" {
		return "q=" + q, nil
	}
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return "", fmt.Errorf("provide video_id, url, or query")
	}
	if strings.HasPrefix(raw, "v=") || strings.HasPrefix(raw, "q=") || strings.HasPrefix(raw, "list=") {
		return raw, nil
	}
	if !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
		if len(raw) == 11 && !strings.ContainsAny(raw, " /?&=") {
			return "v=" + raw, nil
		}
		return "q=" + raw, nil
	}

	u, err := url.Parse(raw)
	if err != nil {
		return "q=" + raw, nil
	}
	qv := u.Query()
	host := strings.ToLower(u.Hostname())
	path := strings.Trim(u.Path, "/")

	if v := qv.Get("v"); v != "" {
		if l := qv.Get("list"); l != "" {
			return "v=" + v + "&list=" + l, nil
		}
		return "v=" + v, nil
	}
	if host == "youtu.be" && path != "" {
		id := strings.Split(path, "/")[0]
		if l := qv.Get("list"); l != "" {
			return "v=" + id + "&list=" + l, nil
		}
		return "v=" + id, nil
	}
	if strings.HasPrefix(path, "shorts/") || strings.HasPrefix(path, "live/") || strings.HasPrefix(path, "embed/") {
		parts := strings.Split(path, "/")
		if len(parts) >= 2 && parts[1] != "" {
			return "v=" + parts[1], nil
		}
	}
	if l := qv.Get("list"); l != "" {
		return "list=" + l, nil
	}
	if sq := qv.Get("search_query"); sq != "" {
		return "q=" + sq, nil
	}
	if q := qv.Get("q"); q != "" {
		return "q=" + q, nil
	}
	if strings.HasPrefix(path, "@") {
		handle := strings.TrimPrefix(strings.Split(path, "/")[0], "@")
		if handle != "" {
			return "q=" + handle, nil
		}
	}
	if strings.HasPrefix(path, "channel/") {
		return "", fmt.Errorf("webOS YouTube app does not support /channel/UC... URLs; pass query='<channel name>' or a specific video_id instead")
	}
	return "q=" + raw, nil
}

func (svc *Service) attachScreenshot(ctx context.Context, res *mcp.CallToolResult, waitMs, defaultWait, maxWait int) *mcp.CallToolResult {
	if waitMs <= 0 {
		waitMs = defaultWait
	}
	if waitMs > maxWait {
		waitMs = maxWait
	}
	select {
	case <-time.After(time.Duration(waitMs) * time.Millisecond):
	case <-ctx.Done():
		return res
	}
	snap, err := capture.Screenshot(ctx, svc.luna, 960, 68)
	if err != nil {
		res.Content = append(res.Content, &mcp.TextContent{Text: "Screenshot error: " + err.Error()})
		return res
	}
	res.Content = append(res.Content, &mcp.ImageContent{
		Data:     snap.JPEG,
		MIMEType: "image/jpeg",
	})
	return res
}

func (svc *Service) registerTools(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "get_tv_state",
		Description: "Get current TV state including power state, active foreground app, volume, and mute status.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ emptyArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		state := svc.buildState(ctx)
		svc.record(ctx, "get_tv_state", "", start, nil, false)
		return textResult(state), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "list_apps",
		Description: "List installed apps on the LG webOS TV along with their app IDs for launch_app.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ emptyArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		apps, err := svc.listCleanApps(ctx)
		svc.record(ctx, "list_apps", "", start, err, false)
		if err != nil {
			return nil, nil, err
		}
		return textResult(map[string]any{"count": len(apps), "apps": apps}), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "list_inputs",
		Description: "List HDMI and external inputs on the TV, including device labels (like PS5) and active signal status.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ emptyArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		inputs, err := svc.listCleanInputs(ctx)
		svc.record(ctx, "list_inputs", "", start, err, false)
		if err != nil {
			return nil, nil, err
		}
		return textResult(map[string]any{"inputs": inputs}), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "launch_app",
		Description: "LOW-LEVEL: Launch an app without navigating inside it. If the user wants to play or reach specific content inside an app (like a Twitch stream or Stremio/Netflix title), ALWAYS call navigate_tv(goal, app_id) or open_content instead!",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args launchAppArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		resp, err := svc.luna.LaunchApp(ctx, args.AppID, args.Params)
		svc.record(ctx, "launch_app", "Launch "+args.AppID, start, err, true)
		if err != nil {
			return nil, nil, err
		}
		res := textResult(resp)
		if args.IncludeScreenshot {
			res = svc.attachScreenshot(ctx, res, args.WaitMs, 1500, 5000)
		}
		return res, nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "open_youtube",
		Description: "Open a YouTube video (video_id or watch URL), playlist, or search query directly on the LG webOS YouTube app in ONE instant call. Note: for channels, pass query='<channel name>' (webOS YouTube does not accept /channel/UC... URLs). Set include_screenshot=true to see search results immediately.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args openYouTubeArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		target, err := formatYouTubeContentTarget(args.VideoID, args.URL, args.Query)
		if err != nil {
			svc.record(ctx, "open_youtube", "", start, err, false)
			return nil, nil, err
		}
		resp, err := svc.luna.LaunchApp(ctx, "youtube.leanback.v4", map[string]any{"contentTarget": target})
		svc.record(ctx, "open_youtube", target, start, err, true)
		if err != nil {
			return nil, nil, err
		}
		res := textResult(map[string]any{"contentTarget": target, "response": resp})
		if args.IncludeScreenshot {
			res = svc.attachScreenshot(ctx, res, args.WaitMs, 2000, 5000)
		}
		return res, nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "open_url",
		Description: "Open any http:// or https:// web URL directly in the LG webOS TV browser.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args openURLArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		parsed, err := url.Parse(strings.TrimSpace(args.URL))
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			err = fmt.Errorf("invalid URL %q (must start with http:// or https://)", args.URL)
			svc.record(ctx, "open_url", args.URL, start, err, false)
			return nil, nil, err
		}
		resp, err := svc.luna.LaunchApp(ctx, "com.webos.app.browser", map[string]any{"target": parsed.String()})
		svc.record(ctx, "open_url", parsed.String(), start, err, true)
		if err != nil {
			return nil, nil, err
		}
		return textResult(map[string]any{"url": parsed.String(), "response": resp}), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "open_content",
		Description: "Open a specific movie, show, video, or URL directly via native webOS deep link (supports youtube, netflix, prime, disney, hbomax, stremio, browser) in ONE instant call instead of navigating menus.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args openContentArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		appKey := strings.ToLower(strings.TrimSpace(args.App))
		target := strings.TrimSpace(args.Target)
		if appKey == "" || target == "" {
			err := fmt.Errorf("both app and target are required")
			svc.record(ctx, "open_content", "", start, err, false)
			return nil, nil, err
		}

		var appID string
		var params map[string]any

		switch appKey {
		case "youtube", "yt", "youtube.leanback.v4":
			appID = "youtube.leanback.v4"
			ct, ferr := formatYouTubeContentTarget("", target, "")
			if ferr != nil {
				svc.record(ctx, "open_content", target, start, ferr, false)
				return nil, nil, ferr
			}
			params = map[string]any{"contentTarget": ct}

		case "netflix":
			appID = "netflix"
			ct := target
			if isAllDigits(ct) {
				ct = "m=https://www.netflix.com/watch/" + ct
			} else if strings.HasPrefix(ct, "http://") || strings.HasPrefix(ct, "https://") {
				ct = "m=" + ct
			}
			params = map[string]any{"contentTarget": ct}

		case "prime", "primevideo", "amazon":
			appID = "amazon"
			params = map[string]any{"contentTarget": target}

		case "disney", "disney+", "disneyplus", "com.disney.disneyplus-prod":
			appID = "com.disney.disneyplus-prod"
			params = map[string]any{"handledBy": "app", "contentTarget": target}

		case "hbomax", "max", "hbo", "com.wbd.stream":
			appID = "com.wbd.stream"
			params = map[string]any{"handledBy": "app", "contentTarget": target}

		case "stremio", "io.strem.tv":
			appID = "io.strem.tv"
			params = map[string]any{"contentTarget": target}

		case "browser", "com.webos.app.browser":
			appID = "com.webos.app.browser"
			params = map[string]any{"target": target}

		default:
			appID = strings.TrimSpace(args.App)
			params = map[string]any{"contentTarget": target}
		}

		resp, err := svc.luna.LaunchApp(ctx, appID, params)
		svc.record(ctx, "open_content", appID+" -> "+target, start, err, true)
		if err != nil {
			return nil, nil, err
		}
		res := textResult(map[string]any{"app_id": appID, "params": params, "response": resp})
		if args.IncludeScreenshot {
			res = svc.attachScreenshot(ctx, res, args.WaitMs, 2000, 5000)
		}
		return res, nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "close_app",
		Description: "Close a running application on the TV by its webOS app ID.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args closeAppArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		resp, err := svc.luna.CloseApp(ctx, args.AppID)
		svc.record(ctx, "close_app", "Close "+args.AppID, start, err, true)
		if err != nil {
			return nil, nil, err
		}
		return textResult(resp), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "switch_input",
		Description: "Switch the TV to an HDMI input by ID (HDMI_1, HDMI_2), app ID (com.webos.app.hdmi2), or device label (e.g. PS5).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args switchInputArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		target := strings.TrimSpace(args.Input)
		appID := ""
		if strings.HasPrefix(target, "com.webos.app.hdmi") {
			appID = target
		} else {
			inputs, err := svc.listCleanInputs(ctx)
			if err == nil {
				needle := strings.ToLower(target)
				for _, in := range inputs {
					id, _ := in["id"].(string)
					label, _ := in["label"].(string)
					aid, _ := in["app_id"].(string)
					if strings.ToLower(id) == needle || strings.Contains(strings.ToLower(label), needle) {
						appID = aid
						break
					}
				}
			}
		}
		if appID == "" {
			err := fmt.Errorf("input %q not found; call list_inputs to see available inputs", args.Input)
			svc.record(ctx, "switch_input", target, start, err, false)
			return nil, nil, err
		}
		resp, err := svc.luna.LaunchApp(ctx, appID, nil)
		svc.record(ctx, "switch_input", "Switch input to "+target, start, err, true)
		if err != nil {
			return nil, nil, err
		}
		return textResult(map[string]any{"switched_to": appID, "response": resp}), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "set_volume",
		Description: "Set the TV speaker/audio volume (0 to 100).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args setVolumeArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		resp, err := svc.luna.SetVolume(ctx, args.Volume)
		svc.record(ctx, "set_volume", fmt.Sprintf("Volume %d", args.Volume), start, err, true)
		if err != nil {
			return nil, nil, err
		}
		return textResult(resp), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "set_mute",
		Description: "Mute or unmute the TV audio.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args setMuteArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		resp, err := svc.luna.SetMute(ctx, args.Muted)
		label := "Unmute"
		if args.Muted {
			label = "Mute"
		}
		svc.record(ctx, "set_mute", label, start, err, true)
		if err != nil {
			return nil, nil, err
		}
		return textResult(resp), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "press_button",
		Description: "LOW-LEVEL: Press remote control button(s). For multi-step UI navigation, ALWAYS call navigate_tv first; on web apps use click_element instead.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args pressButtonArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		var buttons []string
		if len(args.Sequence) > 0 {
			buttons = args.Sequence
			if len(buttons) > 15 {
				buttons = buttons[:15]
			}
		} else if strings.TrimSpace(args.Button) != "" {
			count := args.Count
			if count <= 0 {
				count = 1
			}
			if count > 10 {
				count = 10
			}
			for i := 0; i < count; i++ {
				buttons = append(buttons, args.Button)
			}
		} else {
			err := fmt.Errorf("provide either button or sequence")
			svc.record(ctx, "press_button", "", start, err, false)
			return nil, nil, err
		}

		var err error
		pressed := make([]string, 0, len(buttons))
		for i, b := range buttons {
			if err = svc.pointer.PressButton(ctx, b); err != nil {
				break
			}
			pressed = append(pressed, strings.ToUpper(strings.TrimSpace(b)))
			if i < len(buttons)-1 {
				time.Sleep(180 * time.Millisecond)
			}
		}
		summary := strings.Join(pressed, ",")
		svc.record(ctx, "press_button", summary, start, err, false)
		if err != nil {
			return nil, nil, err
		}
		res := textResult(map[string]any{"ok": true, "pressed": pressed})
		if args.IncludeScreenshot {
			res = svc.attachScreenshot(ctx, res, args.WaitMs, 600, 4000)
		}
		return res, nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "type_text",
		Description: "Type text into the currently focused on-screen keyboard / search box, with optional Enter submit and optional include_screenshot=true.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args typeTextArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		resp, err := svc.luna.InsertText(ctx, args.Text, args.Replace)
		if err == nil && args.Submit {
			time.Sleep(150 * time.Millisecond)
			_, err = svc.luna.SendEnterKey(ctx)
		}
		svc.record(ctx, "type_text", fmt.Sprintf("Type %q", args.Text), start, err, false)
		if err != nil {
			return nil, nil, err
		}
		res := textResult(resp)
		if args.IncludeScreenshot {
			res = svc.attachScreenshot(ctx, res, args.WaitMs, 800, 4000)
		}
		return res, nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "take_screenshot",
		Description: "LOW-LEVEL FALLBACK: Capture a JPEG screenshot of the TV. Do NOT use this for multi-step navigation (call navigate_tv instead) or web apps (call read_screen_text instead). Only use when the user explicitly asks to see the screen or navigate_tv could not finish.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args screenshotArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		res, err := capture.Screenshot(ctx, svc.luna, args.MaxWidth, 68)
		svc.record(ctx, "take_screenshot", "Screenshot", start, err, false)
		if err != nil {
			return nil, nil, err
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.ImageContent{
					Data:     res.JPEG,
					MIMEType: "image/jpeg",
				},
				&mcp.TextContent{
					Text: fmt.Sprintf("Captured TV screen (%dx%d JPEG, %d bytes)", res.Width, res.Height, len(res.JPEG)),
				},
			},
		}, nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "read_screen_text",
		Description: "FAST (~30ms) text-only snapshot of what is on screen in webOS web apps (Twitch, Disney+, HBO Max, Stremio, Crunchyroll, LG Channels, Browser) via Chromium DevTools: returns title, focused element, visible clickable items, and visible text. Always prefer this over take_screenshot on web apps! If available=false (native app/HDMI), fall back to take_screenshot.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args readScreenTextArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		fgID := strings.TrimSpace(args.AppID)
		if fgID == "" {
			if fg, err := svc.luna.GetForegroundApp(ctx); err == nil {
				fgID, _ = fg["appId"].(string)
			}
		}
		target, allPages, err := svc.cdp.FindPage(ctx, fgID)
		if err != nil {
			svc.record(ctx, "read_screen_text", fgID, start, err, false)
			return nil, nil, err
		}
		if target == nil {
			openWebApps := make([]string, 0, len(allPages))
			for _, p := range allPages {
				openWebApps = append(openWebApps, p.Description)
			}
			svc.record(ctx, "read_screen_text", fgID+" (native)", start, nil, false)
			return textResult(map[string]any{
				"available":      false,
				"foreground_app": fgID,
				"open_web_apps":  openWebApps,
				"hint":           "Foreground app is native/HDMI (no web DOM). Use take_screenshot instead.",
			}), nil, nil
		}
		data, err := svc.cdp.ReadScreen(ctx, target)
		svc.record(ctx, "read_screen_text", target.Description, start, err, false)
		if err != nil {
			return nil, nil, err
		}
		return textResult(data), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "click_element",
		Description: "Directly click/activate a visible UI element on screen by matching its text or label (e.g. 'alanzoka', 'Search', 'Play') in webOS web apps (Twitch, Disney+, HBO Max, Stremio, Crunchyroll) — WAY faster than D-pad navigation! Set include_screen_text=true to see the updated page text in the same call.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args clickElementArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		fgID := ""
		if fg, err := svc.luna.GetForegroundApp(ctx); err == nil {
			fgID, _ = fg["appId"].(string)
		}
		target, _, err := svc.cdp.FindPage(ctx, fgID)
		if err != nil {
			svc.record(ctx, "click_element", args.Text, start, err, false)
			return nil, nil, err
		}
		if target == nil {
			err := fmt.Errorf("foreground app %q has no web DOM; use press_button instead", fgID)
			svc.record(ctx, "click_element", args.Text, start, err, false)
			return nil, nil, err
		}
		info, err := svc.cdp.ClickText(ctx, target, args.Text, args.MatchIndex)
		svc.record(ctx, "click_element", fmt.Sprintf("Click %q (%s)", args.Text, target.Description), start, err, false)
		if err != nil {
			return nil, nil, err
		}
		if args.IncludeScreenText {
			waitMs := args.WaitMs
			if waitMs <= 0 {
				waitMs = 700
			}
			if waitMs > 4000 {
				waitMs = 4000
			}
			select {
			case <-time.After(time.Duration(waitMs) * time.Millisecond):
			case <-ctx.Done():
			}
			if updated, err2 := svc.cdp.ReadScreen(ctx, target); err2 == nil {
				info["updated_screen"] = updated
			}
		}
		return textResult(info), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "navigate_tv",
		Description: "FASTEST zero-cost ($0) way for multi-step UI navigation inside NON-DEEPLINK apps (Twitch, Stremio, Crunchyroll, Fun Play, Ligga Play, etc.). Runs Tier-1 local CDP fast-paths (auto first-profile, instant visible match click, direct SPA search route jump) + Tier-2 free Gemini 3.5 Flash-Lite DOM loop in ONE call, and ALWAYS returns the final screen DOM state (plus screenshot if achieved=false or on native apps). Disabled for deep-link apps (YouTube, Netflix, Prime Video, Disney+, HBO Max, Browser, LG Channels) — use open_content/open_youtube/open_url for those instead.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args navigateTVArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		var res *navigator.RunResult
		var err error
		if fk := svc.store.GeminiFlashAPIKey(); strings.TrimSpace(fk) != "" {
			res, err = svc.nav.RunFree(ctx, fk, args.Goal, args.AppID, args.SearchText, args.MaxSteps)
		} else {
			res, err = svc.nav.Run(ctx, svc.store.GeminiAPIKey(), args.Goal, args.AppID, args.SearchText, args.MaxSteps)
		}
		svc.record(ctx, "navigate_tv", args.Goal, start, err, true)
		if err != nil {
			return nil, nil, err
		}
		out := textResult(res)
		if len(res.FinalJPEG) > 0 {
			out.Content = append(out.Content, &mcp.ImageContent{
				Data:     res.FinalJPEG,
				MIMEType: "image/jpeg",
			})
		}
		return out, nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "get_settings",
		Description: "Read TV system settings for a category (e.g. category='picture', keys=['brightness','backlight','pictureMode']).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args getSettingsArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		resp, err := svc.luna.GetSettings(ctx, args.Category, args.Keys)
		svc.record(ctx, "get_settings", args.Category, start, err, false)
		if err != nil {
			return nil, nil, err
		}
		return textResult(resp), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "set_settings",
		Description: "Update TV system settings for a category (e.g. category='picture', settings={'backlight': 60}).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args setSettingsArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		resp, err := svc.luna.SetSettings(ctx, args.Category, args.Settings)
		svc.record(ctx, "set_settings", "Settings: "+args.Category, start, err, true)
		if err != nil {
			return nil, nil, err
		}
		return textResult(resp), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "show_toast",
		Description: "Display a short toast notification banner on the TV screen.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args showToastArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		resp, err := svc.luna.ShowToast(ctx, args.Message)
		svc.record(ctx, "show_toast", args.Message, start, err, false)
		if err != nil {
			return nil, nil, err
		}
		return textResult(resp), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "power_control",
		Description: "Control TV display/power: 'screen_off' (panel off, stays reachable), 'screen_on', or 'power_off' (full standby, requires allow_power_off enabled on TV).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args powerControlArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		var resp map[string]any
		var err error
		switch strings.ToLower(strings.TrimSpace(args.Action)) {
		case "screen_off":
			resp, err = svc.luna.TurnOffScreen(ctx)
		case "screen_on":
			resp, err = svc.luna.TurnOnScreen(ctx)
		case "power_off":
			if !svc.store.AllowPowerOff() {
				err = fmt.Errorf("power_off is disabled in TV companion app settings (enable 'Allow Power Off' first)")
			} else {
				resp, err = svc.luna.PowerOff(ctx)
			}
		default:
			err = fmt.Errorf("unknown action %q (use screen_off, screen_on, or power_off)", args.Action)
		}
		svc.record(ctx, "power_control", args.Action, start, err, false)
		if err != nil {
			return nil, nil, err
		}
		return textResult(resp), nil, nil
	})
}
