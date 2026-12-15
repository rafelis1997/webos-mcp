package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"webos-mcp/internal/audit"
	"webos-mcp/internal/capture"
	"webos-mcp/internal/cdp"
	"webos-mcp/internal/config"
	"webos-mcp/internal/input"
	"webos-mcp/internal/luna"
	"webos-mcp/internal/navigator"
	"webos-mcp/internal/timer"
	"webos-mcp/internal/websearch"
	"webos-mcp/internal/wol"
)

const flashModel = "gemini-3.5-flash-lite"

type ActionRecord struct {
	Tool       string `json:"tool"`
	Summary    string `json:"summary,omitempty"`
	OK         bool   `json:"ok"`
	DurationMs int64  `json:"duration_ms"`
}

type Result struct {
	Reply   string         `json:"reply"`
	Actions []ActionRecord `json:"actions"`
	TotalMs int64          `json:"total_ms"`
	Model   string         `json:"model"`
}

type Runner struct {
	store   *config.Store
	audit   *audit.Log
	luna    *luna.Client
	pointer *input.Pointer
	cdp     *cdp.Client
	nav     *navigator.Runner
	sleep   *timer.SleepManager
	search  *websearch.Client
	mem     *Memory
	http    *http.Client
}

func New(store *config.Store, auditLog *audit.Log, l *luna.Client, p *input.Pointer, c *cdp.Client, nav *navigator.Runner, sleep *timer.SleepManager) *Runner {
	if sleep == nil {
		sleep = timer.NewSleepManager(l)
	}
	return &Runner{
		store:   store,
		audit:   auditLog,
		luna:    l,
		pointer: p,
		cdp:     c,
		nav:     nav,
		sleep:   sleep,
		search:  websearch.New(),
		mem:     NewMemory(),
		http:    &http.Client{Timeout: 30 * time.Second},
	}
}

func (r *Runner) RunText(ctx context.Context, clientLabel, text string) (*Result, error) {
	return r.RunTextWithProgress(ctx, clientLabel, text, false, nil)
}

func (r *Runner) RunTextWithProgress(ctx context.Context, clientLabel, text string, suppressToast bool, onProgress func(label string)) (*Result, error) {
	parts := []map[string]any{
		{"text": text},
	}
	return r.run(ctx, clientLabel, text, text, nil, "", parts, suppressToast, onProgress)
}

func (r *Runner) RunAudio(ctx context.Context, clientLabel string, audio []byte, mimeType string) (*Result, error) {
	return r.RunAudioWithProgress(ctx, clientLabel, audio, mimeType, false, nil)
}

func (r *Runner) RunAudioWithProgress(ctx context.Context, clientLabel string, audio []byte, mimeType string, suppressToast bool, onProgress func(label string)) (*Result, error) {
	if mimeType == "" {
		mimeType = "audio/wav"
	}
	// Strip codec params like "audio/webm;codecs=opus" -> "audio/webm"
	if idx := strings.Index(mimeType, ";"); idx > 0 {
		mimeType = strings.TrimSpace(mimeType[:idx])
	}
	parts := []map[string]any{
		{"text": "Listen to the user's spoken TV command (may be in Portuguese or English) and execute it immediately using the TV tools. Reply concisely in the same language."},
		{
			"inlineData": map[string]any{
				"mimeType": mimeType,
				"data":     base64.StdEncoding.EncodeToString(audio),
			},
		},
	}
	return r.run(ctx, clientLabel, "[voice command]", "", audio, mimeType, parts, suppressToast, onProgress)
}

func friendlyToolLabel(name string, args map[string]any) string {
	switch name {
	case "set_volume":
		return fmt.Sprintf("Ajustando volume para %d...", intArg(args, "volume"))
	case "set_mute":
		if boolArg(args, "muted") {
			return "Silenciando TV..."
		}
		return "Reativando som..."
	case "open_youtube":
		if q := strArg(args, "query"); q != "" {
			return "Abrindo YouTube: " + q
		}
		return "Abrindo YouTube..."
	case "open_content":
		if app := strArg(args, "app"); app != "" {
			return "Abrindo " + strings.ToUpper(app[:1]) + app[1:] + "..."
		}
		return "Abrindo conteúdo..."
	case "navigate_tv":
		return "Navegando no app..."
	case "switch_input":
		if inp := strArg(args, "input"); inp != "" {
			return "Trocando para " + inp + "..."
		}
		return "Trocando entrada..."
	case "launch_app":
		return "Abrindo aplicativo..."
	case "press_button", "click_element":
		return "Controlando tela..."
	case "type_text":
		return "Digitando..."
	case "power_control":
		if strArg(args, "action") == "screen_off" {
			return "Apagando a tela..."
		}
		return "Ajustando energia..."
	case "take_screenshot":
		return "Analisando a tela..."
	case "set_sleep_timer":
		mins := intArg(args, "minutes")
		if mins > 0 {
			return fmt.Sprintf("Programando timer (%d min)...", mins)
		}
		return "Programando timer..."
	case "cancel_sleep_timer":
		return "Cancelando timer..."
	case "set_picture":
		return "Ajustando imagem..."
	case "apply_scene":
		if sc := strArg(args, "scene"); sc != "" {
			return "Aplicando modo " + sc + "..."
		}
		return "Aplicando modo..."
	case "wake_pc":
		return "Acordando o PC..."
	case "web_search":
		return "Pesquisando na web..."
	case "save_glossary_term":
		if t := strArg(args, "term"); t != "" {
			return "Salvando no dicionário: " + t
		}
		return "Salvando no dicionário..."
	case "remove_glossary_term":
		return "Removendo do dicionário..."
	default:
		return "Executando..."
	}
}

func (r *Runner) run(ctx context.Context, clientLabel, labelSummary, plainText string, rawAudio []byte, audioMime string, initialParts []map[string]any, suppressToast bool, onProgress func(label string)) (*Result, error) {
	provider := r.store.AIProvider()
	model := r.store.AIModel()

	var apiKey string
	switch provider {
	case "anthropic":
		apiKey = strings.TrimSpace(r.store.AnthropicAPIKey())
		if apiKey == "" {
			return nil, fmt.Errorf("chave API da Anthropic (Claude) não configurada — configure em /remote")
		}
	case "openai":
		apiKey = strings.TrimSpace(r.store.OpenAIAPIKey())
		if apiKey == "" {
			return nil, fmt.Errorf("chave API da OpenAI (GPT) não configurada — configure em /remote")
		}
	default:
		provider = "google"
		apiKey = strings.TrimSpace(r.store.GeminiFlashAPIKey())
		if apiKey == "" {
			return nil, fmt.Errorf("chave API do Google Gemini não configurada — configure em /remote")
		}
	}

	started := time.Now()
	actions := make([]ActionRecord, 0, 8)

	// Gather quick live TV state snapshot upfront (~80ms) so Gemini doesn't waste a turn calling get_tv_state!
	fgApp := ""
	volStr := ""
	webState := ""
	if fg, err := r.luna.GetForegroundApp(ctx); err == nil {
		fgApp, _ = fg["appId"].(string)
	}
	if vol, err := r.luna.GetVolume(ctx); err == nil {
		volStr = fmt.Sprintf("volume=%v muted=%v", vol["volume"], vol["muteStatus"])
	}
	if fgApp != "" {
		cctx, ccancel := context.WithTimeout(ctx, 400*time.Millisecond)
		if target, _, err := r.cdp.FindPage(cctx, fgApp); err == nil && target != nil {
			webState = fmt.Sprintf(", web_page_url=%q, web_page_title=%q", target.URL, target.Title)
		}
		ccancel()
	}

	if strings.Contains(strings.ToLower(labelSummary), "nova conversa") || strings.Contains(strings.ToLower(labelSummary), "esquece") || strings.Contains(strings.ToLower(labelSummary), "reset chat") {
		r.mem.Clear()
	}

	recentHistory := r.mem.FormatForPrompt()

	defaultGlossary := []string{
		"Rakin", "Alanzoka", "Gaules", "Podpah", "CazéTV", "Loud Coringa", "Baiano", "Cellbit",
		"Flow Podcast", "Inteligência Ltda", "One Piece", "Black Clover", "Jujutsu Kaisen",
		"Demon Slayer", "Stremio", "Crunchyroll", "Moonlight", "PS5",
	}
	glossary := append(defaultGlossary, r.store.VoiceGlossary()...)

	sleepNote := ""
	if st := r.sleep.Status(); st.Active {
		sleepNote = fmt.Sprintf(", active_sleep_timer=%s in %ds", st.Action, st.RemainingSeconds)
	}

	nowStr := time.Now().Format("2006-01-02 15:04")
	sysPrompt := fmt.Sprintf(
		"You are an ultra-fast AI assistant running directly on an LG webOS 25 Smart TV (Brazilian Portuguese household).\n"+
			"Current local time: %s. Current TV state: foreground_app=%q, %s%s%s.\n"+
			"Installed key apps: YouTube (youtube.leanback.v4), Netflix (netflix), Prime Video (amazon), Disney+ (com.disney.disneyplus-prod), HBO Max (com.wbd.stream), Twitch (tv.twitch.tv.starshot.lg), Crunchyroll (com.crunchyroll.webapp), Stremio (io.strem.tv), Moonlight/PC (com.limelight.webos), Browser (com.webos.app.browser), HDMI_2=PS5.\n"+
			"Known favorite channels/streamers/shows (prefer these exact spellings when PT-BR audio sounds phonetically close, e.g. 'Haquino'/'Raquim'/'Raquinn' -> 'Rakin'): %s.\n"+
			"Rules for maximum speed:\n"+
			"1. To simply open an app (YouTube, Netflix, Prime Video, Disney+, HBO Max, Twitch, Crunchyroll, Stremio, Moonlight), call launch_app(app_id) ONCE and STOP IMMEDIATELY. Never loop or call navigate_tv just to open an app.\n"+
			"2. For YouTube videos/channels/searches: use open_youtube (pass video_id, watch URL, or query='<channel or search>'). For Netflix/Prime/Disney+/HBO Max specific titles (including URLs from web_search links): use open_content(app, target) ONCE and stop.\n"+
			"3. For a specific channel/live/anime/movie inside Twitch, Crunchyroll, or Stremio: call navigate_tv(goal, app_id, search_text) ONCE with the exact channel slug or title in search_text (e.g. for Alanzoka on Twitch pass app_id='tv.twitch.tv.starshot.lg', search_text='alanzoka'). When navigate_tv returns, STOP immediately and reply — do NOT retry navigate_tv in a loop!\n"+
			"4. For HDMI/PS5: call switch_input(input='PS5'). For volume/mute: set_volume / set_mute.\n"+
			"5. If ANY app (Crunchyroll, Netflix, Disney+, HBO Max, Prime Video, etc.) shows a profile selection screen ('Quem está assistindo?' / 'Who's watching?'), ALWAYS automatically select the FIRST profile immediately without asking.\n"+
			"6. Screen Vision Q&A & Live Translation: if the user asks what is on screen ('Que filme/jogo/anime/vídeo é esse?', 'Quem é esse streamer?', 'Traduz a tela', 'O que tá escrito?', 'Resume isso'), ALWAYS trust web_page_url/web_page_title and read_screen_text for exact streamer/channel/show/episode names — NEVER guess a streamer from a face alone when the app URL or DOM shows it! Call take_screenshot for visual questions (what game/scene/text is shown); if drm_blocked=true, explain briefly that DRM blocked capture on this app. Give a clear, helpful answer (short answers show in the bottom bar; detailed answers >140 chars open automatically in a readable right-side card).\n"+
			"7. Sleep Timer & Audio-Only: for 'apaga a tela' / 'modo só áudio' / 'desliga só a tela', call power_control(action='screen_off'). For 'liga/acende a tela', call power_control(action='screen_on'). For 'desliga a TV em X minutos' or 'apaga a tela em X minutos', call set_sleep_timer(minutes, action). For 'cancela o timer', call cancel_sleep_timer().\n"+
			"8. Scenes & Picture: for 'modo cinema', 'modo PS5'/'modo jogo', 'modo noite', 'modo normal/dia', or 'modo esportes', call apply_scene(scene). For brightness/backlight/picture mode tweaks ('diminui o brilho', 'brilho em 40', 'modo filmmaker', 'economia de energia'), call set_picture.\n"+
			"9. PC / Moonlight / Wake-on-LAN: for 'abre o PC', 'liga o PC', 'abre o Moonlight', call wake_pc(launch_moonlight=true) — or launch_moonlight=false if they only asked to turn on the PC.\n"+
			"10. Background Web Search: for live or factual questions (where to stream a movie/series/anime in Brazil -> use kind='streaming' with ONLY the title in query; weather/rain -> kind='weather'; dollar/euro/bitcoin -> kind='currency'; sports scores/news/facts -> kind='auto'), call web_search silently in the background — it does NOT open any browser or disturb the screen! For simple facts reply in 1 sentence; for detailed topics (builds, guides, lists, summaries) you may write up to ~550 chars cleanly formatted with short line breaks (it opens in a right-side reading card).\n"+
			"11. Dictionary: if the user asks to add/learn/save a word, channel, streamer, anime, or spelling to the dictionary (including spelling it letter by letter like 'R-A-K-I-N' or 'quando eu falar X é Y'), call save_glossary_term(term, alias). To delete one, call remove_glossary_term(term).\n"+
			"12. Execute immediately and reply in plain text ONLY (no Markdown **asterisks** or backticks) in the user's language (1 short sentence for TV control actions; concise or nicely structured multi-line text up to ~550 chars for rich web/vision answers).%s",
		nowStr, fgApp, volStr, webState, sleepNote, strings.Join(glossary, ", "), recentHistory,
	)

	var finalReply string
	var runErr error

	switch provider {
	case "openai", "anthropic":
		userText := strings.TrimSpace(plainText)
		if userText == "" && len(rawAudio) > 0 {
			if onProgress != nil {
				onProgress("Transcrevendo áudio...")
			}
			var terr error
			userText, terr = r.transcribeAudio(ctx, rawAudio, audioMime)
			if terr != nil {
				r.audit.Add(audit.Entry{
					Client:     clientLabel,
					Tool:       provider + "_agent",
					Summary:    labelSummary,
					OK:         false,
					Error:      terr.Error(),
					DurationMs: time.Since(started).Milliseconds(),
				})
				return nil, terr
			}
			labelSummary = userText
		}
		if provider == "openai" {
			finalReply, runErr = r.runOpenAILoop(ctx, apiKey, model, sysPrompt, userText, onProgress, &actions)
		} else {
			finalReply, runErr = r.runAnthropicLoop(ctx, apiKey, model, sysPrompt, userText, onProgress, &actions)
		}
		if runErr != nil {
			r.audit.Add(audit.Entry{
				Client:     clientLabel,
				Tool:       provider + "_agent",
				Summary:    labelSummary,
				OK:         false,
				Error:      runErr.Error(),
				DurationMs: time.Since(started).Milliseconds(),
			})
			return nil, runErr
		}

	default:
		contents := []map[string]any{
			{"role": "user", "parts": initialParts},
		}
		const maxTurns = 4

		for turn := 0; turn < maxTurns; turn++ {
			resp, err := r.callFlash(ctx, apiKey, model, sysPrompt, contents)
			if err != nil {
				r.audit.Add(audit.Entry{
					Client:     clientLabel,
					Tool:       "flash_agent",
					Summary:    labelSummary,
					OK:         false,
					Error:      err.Error(),
					DurationMs: time.Since(started).Milliseconds(),
				})
				return nil, err
			}

			if len(resp.Candidates) == 0 {
				break
			}
			cand := resp.Candidates[0]
			contents = append(contents, map[string]any{
				"role":  "model",
				"parts": cand.Content.Parts,
			})

			var fnCalls []geminiFunctionCall
			var textBits []string
			for _, rawPart := range cand.Content.Parts {
				var p geminiPart
				if err := json.Unmarshal(rawPart, &p); err != nil {
					continue
				}
				if p.Thought {
					continue
				}
				if p.FunctionCall != nil {
					fnCalls = append(fnCalls, *p.FunctionCall)
				}
				if strings.TrimSpace(p.Text) != "" {
					textBits = append(textBits, strings.TrimSpace(p.Text))
				}
			}

			if len(fnCalls) == 0 {
				finalReply = strings.Join(textBits, " ")
				break
			}

			// Execute all requested tool calls locally in-process!
			responseParts := make([]map[string]any, 0, len(fnCalls))
			var attachedImages [][]byte

			for _, fc := range fnCalls {
				if onProgress != nil {
					onProgress(friendlyToolLabel(fc.Name, fc.Args))
				}
				t0 := time.Now()
				toolRes, imgBytes, sum, terr := r.execTool(ctx, fc.Name, fc.Args)
				dur := time.Since(t0).Milliseconds()
				actions = append(actions, ActionRecord{
					Tool:       fc.Name,
					Summary:    sum,
					OK:         terr == nil,
					DurationMs: dur,
				})

				var payload map[string]any
				if terr != nil {
					payload = map[string]any{"error": terr.Error()}
				} else if m, ok := toolRes.(map[string]any); ok {
					payload = m
				} else {
					payload = map[string]any{"result": toolRes}
				}

				responseParts = append(responseParts, map[string]any{
					"functionResponse": map[string]any{
						"name":     fc.Name,
						"response": payload,
					},
				})
				if len(imgBytes) > 0 {
					attachedImages = append(attachedImages, imgBytes)
				}
			}

			contents = append(contents, map[string]any{
				"role":  "user",
				"parts": responseParts,
			})
			if len(attachedImages) > 0 {
				imgParts := make([]map[string]any, 0, len(attachedImages)+1)
				imgParts = append(imgParts, map[string]any{"text": "Current TV screenshot from the tool above:"})
				for _, img := range attachedImages {
					imgParts = append(imgParts, map[string]any{
						"inlineData": map[string]any{
							"mimeType": "image/jpeg",
							"data":     base64.StdEncoding.EncodeToString(img),
						},
					})
				}
				contents = append(contents, map[string]any{
					"role":  "user",
					"parts": imgParts,
				})
			}
		}
	}

	if finalReply == "" {
		finalReply = "Feito!"
	}

	totalMs := time.Since(started).Milliseconds()
	// Record compact turn into 60s conversation memory for natural follow-ups.
	actionLabels := make([]string, 0, len(actions))
	for _, a := range actions {
		if a.Summary != "" {
			actionLabels = append(actionLabels, fmt.Sprintf("%s(%s)", a.Tool, a.Summary))
		} else {
			actionLabels = append(actionLabels, a.Tool)
		}
	}
	appAfter := fgApp
	if fg, err := r.luna.GetForegroundApp(ctx); err == nil {
		if id, _ := fg["appId"].(string); id != "" && id != "amazon.alexapr" && id != "org.webosbrew.mcp.overlay" {
			appAfter = id
		}
	}
	r.mem.Add(MemoryTurn{
		Timestamp: time.Now(),
		UserHint:  labelSummary,
		Actions:   actionLabels,
		Reply:     finalReply,
		AppAfter:  appAfter,
	})

	r.audit.Add(audit.Entry{
		Client:     clientLabel,
		Tool:       "flash_agent",
		Summary:    fmt.Sprintf("%s -> %d actions", labelSummary, len(actions)),
		OK:         true,
		DurationMs: totalMs,
	})

	if !suppressToast && r.store.ToastOnAction() && finalReply != "" {
		msg := finalReply
		if len(msg) > 120 {
			msg = msg[:120] + "..."
		}
		go func(m string) {
			tctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, _ = r.luna.ShowToast(tctx, "TV AI: "+m)
		}(msg)
	}

	return &Result{
		Reply:   finalReply,
		Actions: actions,
		TotalMs: totalMs,
		Model:   model,
	}, nil
}

type geminiFunctionCall struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args,omitempty"`
}

type geminiPart struct {
	Text         string              `json:"text,omitempty"`
	Thought      bool                `json:"thought,omitempty"`
	FunctionCall *geminiFunctionCall `json:"functionCall,omitempty"`
}

type geminiResponse struct {
	Candidates []struct {
		Content struct {
			Role  string            `json:"role"`
			Parts []json.RawMessage `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
	Error *struct {
		Code    any    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (r *Runner) callFlash(ctx context.Context, apiKey, model, sysPrompt string, contents []map[string]any) (*geminiResponse, error) {
	if strings.TrimSpace(model) == "" {
		model = flashModel
	}
	endpoint := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent", model)
	genCfg := map[string]any{
		"temperature": 0.1,
	}
	if strings.HasPrefix(model, "gemini-3") {
		genCfg["thinkingConfig"] = map[string]any{"thinkingLevel": "LOW"}
	} else if strings.HasPrefix(model, "gemini-2.5") {
		genCfg["thinkingConfig"] = map[string]any{"thinkingBudget": 0}
	}
	reqBody := map[string]any{
		"systemInstruction": map[string]any{
			"parts": []map[string]any{{"text": sysPrompt}},
		},
		"contents": contents,
		"tools": []map[string]any{
			{"functionDeclarations": toolDeclarations()},
		},
		"generationConfig": genCfg,
	}

	raw, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-goog-api-key", apiKey)

		resp, err := r.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("gemini flash request: %w", err)
		}
		respBytes, rerr := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
		_ = resp.Body.Close()
		if rerr != nil {
			return nil, rerr
		}

		var parsed geminiResponse
		if err := json.Unmarshal(respBytes, &parsed); err != nil {
			lastErr = fmt.Errorf("decode flash response (HTTP %d): %w (%s)", resp.StatusCode, err, string(respBytes))
			if (resp.StatusCode == 503 || resp.StatusCode == 429) && attempt == 0 {
				time.Sleep(700 * time.Millisecond)
				continue
			}
			return nil, lastErr
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			msg := string(respBytes)
			if parsed.Error != nil && parsed.Error.Message != "" {
				msg = parsed.Error.Message
			}
			lastErr = fmt.Errorf("gemini flash HTTP %d: %s", resp.StatusCode, msg)
			if (resp.StatusCode == 503 || resp.StatusCode == 429) && attempt == 0 {
				time.Sleep(700 * time.Millisecond)
				continue
			}
			return nil, lastErr
		}
		return &parsed, nil
	}
	return nil, lastErr
}

func strArg(m map[string]any, k string) string {
	v, _ := m[k].(string)
	return strings.TrimSpace(v)
}

func intArg(m map[string]any, k string) int {
	if v, ok := m[k].(float64); ok {
		return int(v)
	}
	return 0
}

func boolArg(m map[string]any, k string) bool {
	v, _ := m[k].(bool)
	return v
}

func (r *Runner) execTool(ctx context.Context, name string, args map[string]any) (any, []byte, string, error) {
	switch name {
	case "get_tv_state":
		st := map[string]any{}
		if fg, err := r.luna.GetForegroundApp(ctx); err == nil {
			st["foreground_app"] = fg["appId"]
		}
		if vol, err := r.luna.GetVolume(ctx); err == nil {
			st["volume"] = vol["volume"]
			st["muted"] = vol["muteStatus"]
		}
		if pwr, err := r.luna.GetPowerState(ctx); err == nil {
			st["power_state"] = pwr["state"]
		}
		return st, nil, "", nil

	case "list_apps":
		raw, err := r.luna.ListApps(ctx)
		if err != nil {
			return nil, nil, "", err
		}
		items, _ := raw["apps"].([]any)
		out := make([]map[string]any, 0, len(items))
		for _, it := range items {
			m, _ := it.(map[string]any)
			vis, _ := m["visible"].(bool)
			if !vis {
				continue
			}
			out = append(out, map[string]any{"id": m["id"], "title": m["title"]})
		}
		return map[string]any{"apps": out}, nil, "", nil

	case "switch_input":
		target := strArg(args, "input")
		appID := ""
		if strings.HasPrefix(target, "com.webos.app.hdmi") {
			appID = target
		} else if raw, err := r.luna.GetInputs(ctx); err == nil {
			devs, _ := raw["devices"].([]any)
			needle := strings.ToLower(target)
			for _, it := range devs {
				m, _ := it.(map[string]any)
				id, _ := m["id"].(string)
				lbl, _ := m["label"].(string)
				aid, _ := m["appId"].(string)
				if strings.ToLower(id) == needle || strings.Contains(strings.ToLower(lbl), needle) {
					appID = aid
					break
				}
			}
		}
		if appID == "" {
			return nil, nil, target, fmt.Errorf("input %q not found", target)
		}
		resp, err := r.luna.LaunchApp(ctx, appID, nil)
		return resp, nil, target, err

	case "set_volume":
		v := intArg(args, "volume")
		resp, err := r.luna.SetVolume(ctx, v)
		return resp, nil, fmt.Sprintf("vol %d", v), err

	case "set_mute":
		m := boolArg(args, "muted")
		resp, err := r.luna.SetMute(ctx, m)
		return resp, nil, fmt.Sprintf("mute=%v", m), err

	case "launch_app":
		id := strArg(args, "app_id")
		resp, err := r.luna.LaunchApp(ctx, id, nil)
		return resp, nil, id, err

	case "close_app":
		id := strArg(args, "app_id")
		resp, err := r.luna.CloseApp(ctx, id)
		return resp, nil, id, err

	case "open_youtube":
		vid := strArg(args, "video_id")
		rawURL := strArg(args, "url")
		q := strArg(args, "query")
		ct := ""
		switch {
		case vid != "":
			ct = "v=" + vid
		case q != "":
			ct = "q=" + q
		case rawURL != "":
			if u, err := url.Parse(rawURL); err == nil {
				if v := u.Query().Get("v"); v != "" {
					ct = "v=" + v
				} else if strings.Contains(u.Host, "youtu.be") {
					ct = "v=" + strings.Trim(u.Path, "/")
				} else if strings.HasPrefix(strings.Trim(u.Path, "/"), "@") {
					ct = "q=" + strings.TrimPrefix(strings.Trim(u.Path, "/"), "@")
				} else {
					ct = "q=" + rawURL
				}
			} else {
				ct = "q=" + rawURL
			}
		default:
			return nil, nil, "", fmt.Errorf("provide video_id, url, or query")
		}
		resp, err := r.luna.LaunchApp(ctx, "youtube.leanback.v4", map[string]any{"contentTarget": ct})
		if err != nil {
			return nil, nil, ct, err
		}
		if q != "" {
			r.store.RecordSuccessfulTerm(q)
		}
		var img []byte
		if boolArg(args, "include_screenshot") {
			time.Sleep(2200 * time.Millisecond)
			if snap, serr := capture.Screenshot(ctx, r.luna, 960, 68); serr == nil {
				img = snap.JPEG
			}
		}
		return map[string]any{"contentTarget": ct, "response": resp}, img, ct, nil

	case "open_content":
		app := strings.ToLower(strArg(args, "app"))
		target := strArg(args, "target")
		appID := app
		params := map[string]any{"contentTarget": target}
		switch app {
		case "netflix":
			appID = "netflix"
			if len(target) > 0 && target[0] >= '0' && target[0] <= '9' {
				params["contentTarget"] = "m=https://www.netflix.com/watch/" + target
			} else if strings.HasPrefix(target, "http") {
				params["contentTarget"] = "m=" + target
			}
		case "prime", "amazon":
			appID = "amazon"
		case "disney", "disney+":
			appID = "com.disney.disneyplus-prod"
			params["handledBy"] = "app"
		case "hbomax", "max":
			appID = "com.wbd.stream"
			params["handledBy"] = "app"
		case "browser":
			appID = "com.webos.app.browser"
			params = map[string]any{"target": target}
		}
		resp, err := r.luna.LaunchApp(ctx, appID, params)
		return resp, nil, appID + "->" + target, err

	case "press_button":
		var buttons []string
		if seq, ok := args["sequence"].([]any); ok && len(seq) > 0 {
			for _, s := range seq {
				if bs, ok := s.(string); ok {
					buttons = append(buttons, bs)
				}
			}
		} else if b := strArg(args, "button"); b != "" {
			cnt := intArg(args, "count")
			if cnt <= 0 {
				cnt = 1
			}
			if cnt > 10 {
				cnt = 10
			}
			for i := 0; i < cnt; i++ {
				buttons = append(buttons, b)
			}
		}
		for i, b := range buttons {
			if err := r.pointer.PressButton(ctx, b); err != nil {
				return nil, nil, strings.Join(buttons, ","), err
			}
			if i < len(buttons)-1 {
				time.Sleep(180 * time.Millisecond)
			}
		}
		return map[string]any{"ok": true, "pressed": buttons}, nil, strings.Join(buttons, ","), nil

	case "type_text":
		txt := strArg(args, "text")
		submit := boolArg(args, "submit")
		if fg, ferr := r.luna.GetForegroundApp(ctx); ferr == nil {
			if fgID, _ := fg["appId"].(string); fgID != "" {
				if target, _, _ := r.cdp.FindPage(ctx, fgID); target != nil {
					if res, cerr := r.cdp.TypeText(ctx, target, txt, submit); cerr == nil {
						return res, nil, txt, nil
					}
				}
			}
		}
		resp, err := r.luna.InsertText(ctx, txt, true)
		if err == nil && submit {
			time.Sleep(150 * time.Millisecond)
			_, err = r.luna.SendEnterKey(ctx)
		}
		return resp, nil, txt, err

	case "read_screen_text":
		fgID := ""
		if fg, err := r.luna.GetForegroundApp(ctx); err == nil {
			fgID, _ = fg["appId"].(string)
		}
		target, _, err := r.cdp.FindPage(ctx, fgID)
		if err != nil {
			return nil, nil, fgID, err
		}
		if target == nil {
			return map[string]any{"available": false, "foreground_app": fgID}, nil, fgID + " (native)", nil
		}
		data, err := r.cdp.ReadScreen(ctx, target)
		return data, nil, target.Description, err

	case "click_element":
		txt := strArg(args, "text")
		fgID := ""
		if fg, err := r.luna.GetForegroundApp(ctx); err == nil {
			fgID, _ = fg["appId"].(string)
		}
		target, _, err := r.cdp.FindPage(ctx, fgID)
		if err != nil || target == nil {
			return nil, nil, txt, fmt.Errorf("no web DOM available for %q", fgID)
		}
		info, err := r.cdp.ClickText(ctx, target, txt, 0)
		if err == nil {
			if found, _ := info["found"].(bool); found {
				if mt, _ := info["matched_text"].(string); mt != "" {
					r.store.RecordSuccessfulTerm(mt)
				}
			}
		}
		return info, nil, txt, err

	case "take_screenshot":
		snap, err := capture.Screenshot(ctx, r.luna, 960, 68)
		if err != nil {
			return nil, nil, "screenshot", err
		}
		res := map[string]any{
			"ok":          true,
			"width":       snap.Width,
			"height":      snap.Height,
			"drm_blocked": snap.LikelyDRMBlank,
		}
		if snap.LikelyDRMBlank {
			res["note"] = "Captured frame is solid black, likely protected by HDCP/DRM on this video app."
		}
		// Enrich screenshot with fast (~30ms) live Web DOM metadata when foreground app is a web app (Twitch, Crunchyroll, Stremio, etc.).
		if fg, ferr := r.luna.GetForegroundApp(ctx); ferr == nil {
			if fgID, _ := fg["appId"].(string); fgID != "" {
				cctx, ccancel := context.WithTimeout(ctx, 600*time.Millisecond)
				if target, _, cerr := r.cdp.FindPage(cctx, fgID); cerr == nil && target != nil {
					res["web_app_url"] = target.URL
					res["web_app_title"] = target.Title
					if dom, derr := r.cdp.ReadScreen(cctx, target); derr == nil {
						if items, ok := dom["items"].([]any); ok && len(items) > 0 {
							limit := len(items)
							if limit > 15 {
								limit = 15
							}
							texts := make([]string, 0, limit)
							for i := 0; i < limit; i++ {
								if it, ok := items[i].(map[string]any); ok {
									if t, _ := it["text"].(string); t != "" {
										texts = append(texts, t)
									}
								}
							}
							if len(texts) > 0 {
								res["web_ui_texts"] = texts
							}
						}
					}
				}
				ccancel()
			}
		}
		return res, snap.JPEG, "screenshot", nil

	case "navigate_tv":
		goal := strArg(args, "goal")
		appID := strArg(args, "app_id")
		search := strArg(args, "search_text")
		// Zero-cost navigation ($0): Tier 1 local CDP fast-paths + Tier 2 free Gemini 3.5 Flash-Lite.
		var res *navigator.RunResult
		var err error
		if fk := r.store.GeminiFlashAPIKey(); strings.TrimSpace(fk) != "" {
			res, err = r.nav.RunFree(ctx, fk, goal, appID, search, 4)
		} else {
			res, err = r.nav.Run(ctx, r.store.GeminiAPIKey(), goal, appID, search, 6)
		}
		if err != nil {
			return nil, nil, goal, err
		}
		if res.Achieved {
			// Auto-learn canonical DOM spelling if a matching card was clicked, else search_text.
			learned := ""
			for _, st := range res.Trace {
				if (st.Action == "direct_click" || strings.HasPrefix(st.Action, "click_")) && len(st.Detail) >= 3 && len(st.Detail) <= 42 {
					learned = st.Detail
				}
			}
			if learned != "" {
				r.store.RecordSuccessfulTerm(learned)
			} else if search != "" {
				r.store.RecordSuccessfulTerm(search)
			}
		}
		var img []byte
		if len(res.FinalJPEG) > 0 {
			img = res.FinalJPEG
		}
		return map[string]any{
			"achieved":       res.Achieved,
			"steps_executed": res.StepsExecuted,
			"foreground_app": res.ForegroundApp,
			"final_screen":   res.FinalScreen,
		}, img, goal, nil

	case "power_control":
		act := strings.ToLower(strArg(args, "action"))
		switch act {
		case "screen_off":
			resp, err := r.luna.TurnOffScreen(ctx)
			return resp, nil, "screen_off", err
		case "screen_on":
			resp, err := r.luna.TurnOnScreen(ctx)
			return resp, nil, "screen_on", err
		case "power_off":
			if !r.store.AllowPowerOff() {
				return nil, nil, "power_off", fmt.Errorf("power_off is disabled on TV")
			}
			resp, err := r.luna.PowerOff(ctx)
			return resp, nil, "power_off", err
		}
		return nil, nil, act, fmt.Errorf("unknown power action %q", act)

	case "set_sleep_timer":
		mins := intArg(args, "minutes")
		act := strings.ToLower(strArg(args, "action"))
		if act == "" {
			act = "power_off"
		}
		st, err := r.sleep.Set(mins, act)
		if err != nil {
			return nil, nil, fmt.Sprintf("%dm %s", mins, act), err
		}
		return st, nil, fmt.Sprintf("%dm %s", mins, act), nil

	case "cancel_sleep_timer":
		was := r.sleep.Cancel()
		return map[string]any{"cancelled": was}, nil, "cancel_timer", nil

	case "set_picture":
		settings := map[string]any{}
		if pm := strArg(args, "picture_mode"); pm != "" {
			settings["pictureMode"] = normalizePictureMode(pm)
		}
		if es := strings.ToLower(strArg(args, "energy_saving")); es != "" {
			settings["energySaving"] = normalizeEnergySaving(es)
		}
		if _, hasBL := args["backlight"]; hasBL {
			bl := clampInt(intArg(args, "backlight"), 0, 100)
			settings["backlight"] = bl
		} else if _, hasDelta := args["backlight_delta"]; hasDelta {
			curBL := 70
			if cur, err := r.luna.GetSettings(ctx, "picture", []string{"backlight"}); err == nil {
				if sm, ok := cur["settings"].(map[string]any); ok {
					curBL = anyToInt(sm["backlight"], 70)
				}
			}
			settings["backlight"] = clampInt(curBL+intArg(args, "backlight_delta"), 0, 100)
		}
		if len(settings) == 0 {
			cur, err := r.luna.GetSettings(ctx, "picture", []string{"pictureMode", "backlight", "brightness", "contrast", "energySaving"})
			return cur, nil, "get_picture", err
		}
		resp, err := r.luna.SetSettings(ctx, "picture", settings)
		return map[string]any{"applied": settings, "response": resp}, nil, fmt.Sprintf("%v", settings), err

	case "apply_scene":
		scene := strings.ToLower(strArg(args, "scene"))
		applied := map[string]any{"scene": scene}
		switch scene {
		case "cinema", "filme", "movie", "filmmaker":
			pic := map[string]any{"pictureMode": "filmMaker", "backlight": 60, "energySaving": "off"}
			if _, err := r.luna.SetSettings(ctx, "picture", pic); err != nil {
				pic["pictureMode"] = "cinema"
				if _, err2 := r.luna.SetSettings(ctx, "picture", pic); err2 != nil {
					return nil, nil, scene, err2
				}
			}
			applied["picture"] = pic
		case "ps5", "game", "jogo", "gamer":
			if _, err := r.luna.LaunchApp(ctx, "com.webos.app.hdmi2", nil); err != nil {
				return nil, nil, scene, err
			}
			applied["input"] = "HDMI_2 (PS5)"
			pic := map[string]any{"pictureMode": "game", "energySaving": "off"}
			if _, err := r.luna.SetSettings(ctx, "picture", pic); err == nil {
				applied["picture"] = pic
			}
		case "night", "noite", "dormir", "noturno":
			pic := map[string]any{"pictureMode": "cinema", "backlight": 25, "energySaving": "med"}
			if _, err := r.luna.SetSettings(ctx, "picture", pic); err != nil {
				return nil, nil, scene, err
			}
			applied["picture"] = pic
			if vol, err := r.luna.GetVolume(ctx); err == nil {
				if curVol := anyToInt(vol["volume"], 0); curVol > 15 {
					if _, err := r.luna.SetVolume(ctx, 12); err == nil {
						applied["volume"] = 12
					}
				}
			}
		case "normal", "day", "dia", "padrao", "padrão":
			pic := map[string]any{"pictureMode": "normal", "backlight": 90, "energySaving": "off"}
			if _, err := r.luna.SetSettings(ctx, "picture", pic); err != nil {
				return nil, nil, scene, err
			}
			applied["picture"] = pic
		case "sports", "esportes", "futebol":
			pic := map[string]any{"pictureMode": "sports", "backlight": 100, "energySaving": "off"}
			if _, err := r.luna.SetSettings(ctx, "picture", pic); err != nil {
				return nil, nil, scene, err
			}
			applied["picture"] = pic
		default:
			return nil, nil, scene, fmt.Errorf("unknown scene %q (use cinema, ps5, night, normal, or sports)", scene)
		}
		return applied, nil, scene, nil

	case "wake_pc":
		launchMoonlight := true
		if _, exists := args["launch_moonlight"]; exists {
			launchMoonlight = boolArg(args, "launch_moonlight")
		}
		mac, broadcast := r.store.WoLConfig()
		hostName := "PC"
		source := "config"
		if mac == "" {
			if host, ok := wol.DiscoverMoonlightHost(""); ok {
				mac = host.MAC
				if broadcast == "" {
					broadcast = host.Broadcast
				}
				if host.Hostname != "" {
					hostName = host.Hostname
				}
				source = "moonlight"
			}
		}
		if mac == "" {
			return nil, nil, "wake_pc", fmt.Errorf("nenhum MAC address configurado nem encontrado no Moonlight")
		}
		if err := wol.Send(mac, broadcast); err != nil {
			return nil, nil, hostName, err
		}
		out := map[string]any{
			"wol_sent":         true,
			"hostname":         hostName,
			"mac":              mac,
			"broadcast":        broadcast,
			"source":           source,
			"launch_moonlight": launchMoonlight,
		}
		if launchMoonlight {
			if _, err := r.luna.LaunchApp(ctx, "com.limelight.webos", nil); err != nil {
				out["moonlight_error"] = err.Error()
			} else {
				out["moonlight_launched"] = true
			}
		}
		return out, nil, hostName, nil

	case "web_search":
		q := strArg(args, "query")
		kind := strArg(args, "kind")
		city := strArg(args, "city")
		if q == "" && kind == "" {
			return nil, nil, "web_search", fmt.Errorf("query is required")
		}
		res := r.search.Search(ctx, q, kind, city)
		return res, nil, q, nil

	case "save_glossary_term":
		term := strArg(args, "term")
		alias := strArg(args, "alias")
		saved, err := r.store.AddGlossaryTerm(term, alias)
		if err != nil {
			return nil, nil, term, err
		}
		return map[string]any{"saved": saved, "glossary": r.store.VoiceGlossary()}, nil, saved, nil

	case "remove_glossary_term":
		term := strArg(args, "term")
		removed, err := r.store.RemoveGlossaryTerm(term)
		if err != nil {
			return nil, nil, term, err
		}
		return map[string]any{"removed": removed, "term": term}, nil, term, nil

	default:
		return nil, nil, name, fmt.Errorf("unknown tool %q", name)
	}
}

func toolDeclarations() []map[string]any {
	return []map[string]any{
		{
			"name":        "open_youtube",
			"description": "Open a YouTube video (video_id or URL) or search query/channel name directly in the YouTube TV app. Set include_screenshot=true if you need to see the search results to pick an item.",
			"parameters": map[string]any{
				"type": "OBJECT",
				"properties": map[string]any{
					"video_id":           map[string]any{"type": "STRING"},
					"url":                map[string]any{"type": "STRING"},
					"query":              map[string]any{"type": "STRING"},
					"include_screenshot": map[string]any{"type": "BOOLEAN"},
				},
			},
		},
		{
			"name":        "open_content",
			"description": "Open content via deep link on netflix, prime, disney, hbomax, or browser.",
			"parameters": map[string]any{
				"type": "OBJECT",
				"properties": map[string]any{
					"app":    map[string]any{"type": "STRING"},
					"target": map[string]any{"type": "STRING"},
				},
				"required": []string{"app", "target"},
			},
		},
		{
			"name":        "navigate_tv",
			"description": "Autonomous fast multi-step navigation inside NON-deeplink apps (Twitch tv.twitch.tv.starshot.lg, Crunchyroll com.crunchyroll.webapp, Stremio io.strem.tv).",
			"parameters": map[string]any{
				"type": "OBJECT",
				"properties": map[string]any{
					"goal":        map[string]any{"type": "STRING"},
					"app_id":      map[string]any{"type": "STRING"},
					"search_text": map[string]any{"type": "STRING"},
				},
				"required": []string{"goal"},
			},
		},
		{
			"name":        "switch_input",
			"description": "Switch HDMI input by label (e.g. PS5) or ID (HDMI_1, HDMI_2, HDMI_3).",
			"parameters": map[string]any{
				"type":       "OBJECT",
				"properties": map[string]any{"input": map[string]any{"type": "STRING"}},
				"required":   []string{"input"},
			},
		},
		{
			"name":        "set_volume",
			"description": "Set TV volume 0-100.",
			"parameters": map[string]any{
				"type":       "OBJECT",
				"properties": map[string]any{"volume": map[string]any{"type": "INTEGER"}},
				"required":   []string{"volume"},
			},
		},
		{
			"name":        "set_mute",
			"description": "Mute or unmute TV audio.",
			"parameters": map[string]any{
				"type":       "OBJECT",
				"properties": map[string]any{"muted": map[string]any{"type": "BOOLEAN"}},
				"required":   []string{"muted"},
			},
		},
		{
			"name":        "launch_app",
			"description": "Launch a webOS app by ID.",
			"parameters": map[string]any{
				"type":       "OBJECT",
				"properties": map[string]any{"app_id": map[string]any{"type": "STRING"}},
				"required":   []string{"app_id"},
			},
		},
		{
			"name":        "press_button",
			"description": "Press remote button(s): UP, DOWN, LEFT, RIGHT, ENTER, BACK, HOME, PLAY, PAUSE, VOLUMEUP, VOLUMEDOWN, MUTE.",
			"parameters": map[string]any{
				"type": "OBJECT",
				"properties": map[string]any{
					"button":   map[string]any{"type": "STRING"},
					"count":    map[string]any{"type": "INTEGER"},
					"sequence": map[string]any{"type": "ARRAY", "items": map[string]any{"type": "STRING"}},
				},
			},
		},
		{
			"name":        "type_text",
			"description": "Type text into focused on-screen input.",
			"parameters": map[string]any{
				"type": "OBJECT",
				"properties": map[string]any{
					"text":   map[string]any{"type": "STRING"},
					"submit": map[string]any{"type": "BOOLEAN"},
				},
				"required": []string{"text"},
			},
		},
		{
			"name":        "read_screen_text",
			"description": "Fast (~30ms) text DOM snapshot of web apps (Twitch, Crunchyroll, Stremio, Disney+, HBO Max).",
			"parameters":  map[string]any{"type": "OBJECT", "properties": map[string]any{}},
		},
		{
			"name":        "click_element",
			"description": "Click a visible element by text in web apps (auto Enter fallback for TV apps).",
			"parameters": map[string]any{
				"type":       "OBJECT",
				"properties": map[string]any{"text": map[string]any{"type": "STRING"}},
				"required":   []string{"text"},
			},
		},
		{
			"name":        "take_screenshot",
			"description": "Capture current TV screenshot to answer visual questions ('what movie/game/anime is this?', 'who is that?'), translate on-screen text, or inspect native apps (YouTube, Netflix, PS5 HDMI, Home).",
			"parameters":  map[string]any{"type": "OBJECT", "properties": map[string]any{}},
		},
		{
			"name":        "list_apps",
			"description": "List installed apps on the TV.",
			"parameters":  map[string]any{"type": "OBJECT", "properties": map[string]any{}},
		},
		{
			"name":        "power_control",
			"description": "Turn screen off/on or power off: action is screen_off, screen_on, or power_off.",
			"parameters": map[string]any{
				"type":       "OBJECT",
				"properties": map[string]any{"action": map[string]any{"type": "STRING"}},
				"required":   []string{"action"},
			},
		},
		{
			"name":        "set_sleep_timer",
			"description": "Schedule an automatic sleep timer to power off the TV or turn off only the screen after N minutes (1-360).",
			"parameters": map[string]any{
				"type": "OBJECT",
				"properties": map[string]any{
					"minutes": map[string]any{"type": "INTEGER", "description": "Minutes until trigger (1 to 360)"},
					"action":  map[string]any{"type": "STRING", "description": "'power_off' (turn off TV, default) or 'screen_off' (audio-only / blank screen)"},
				},
				"required": []string{"minutes"},
			},
		},
		{
			"name":        "cancel_sleep_timer",
			"description": "Cancel any active sleep timer on the TV.",
			"parameters":  map[string]any{"type": "OBJECT", "properties": map[string]any{}},
		},
		{
			"name":        "set_picture",
			"description": "Adjust TV picture settings: picture_mode (vivid, normal, eco, cinema, filmMaker, sports, game), backlight (0-100 absolute OLED/panel brightness), backlight_delta (-100 to +100 relative adjustment), or energy_saving (off, auto, min, med, max).",
			"parameters": map[string]any{
				"type": "OBJECT",
				"properties": map[string]any{
					"picture_mode":    map[string]any{"type": "STRING"},
					"backlight":       map[string]any{"type": "INTEGER"},
					"backlight_delta": map[string]any{"type": "INTEGER"},
					"energy_saving":   map[string]any{"type": "STRING"},
				},
			},
		},
		{
			"name":        "apply_scene",
			"description": "Apply a multi-setting TV scene preset: 'cinema' (Filmmaker mode + 60% brightness), 'ps5' (switch to HDMI 2 + Game mode), 'night' (Cinema + 25% brightness + med energy saving + cap volume at 12), 'normal' (Normal + 90% brightness), or 'sports' (Sports + 100% brightness).",
			"parameters": map[string]any{
				"type": "OBJECT",
				"properties": map[string]any{
					"scene": map[string]any{"type": "STRING", "description": "One of: cinema, ps5, night, normal, sports"},
				},
				"required": []string{"scene"},
			},
		},
		{
			"name":        "wake_pc",
			"description": "Send a Wake-on-LAN magic packet to wake up the user's gaming PC on the LAN and optionally launch Moonlight (com.limelight.webos).",
			"parameters": map[string]any{
				"type": "OBJECT",
				"properties": map[string]any{
					"launch_moonlight": map[string]any{"type": "BOOLEAN", "description": "Launch Moonlight app on TV after sending WoL (default true)"},
				},
			},
		},
		{
			"name":        "web_search",
			"description": "Silently search the web in the background (without opening a browser) for live info: Brazil streaming availability & IMDb score of movies/series/anime (kind='streaming', pass ONLY the title in query), weather/rain (kind='weather'), currency rates USD/EUR/BTC in BRL (kind='currency'), or news/sports/Wikipedia facts (kind='auto').",
			"parameters": map[string]any{
				"type": "OBJECT",
				"properties": map[string]any{
					"query": map[string]any{"type": "STRING", "description": "Search query (for kind='streaming', pass ONLY the movie/series/anime title, e.g. 'Interestelar')"},
					"kind":  map[string]any{"type": "STRING", "description": "Optional: 'auto' (default), 'streaming', 'weather', 'currency', or 'general'"},
					"city":  map[string]any{"type": "STRING", "description": "Optional city name for weather queries (omit to auto-detect TV's city)"},
				},
				"required": []string{"query"},
			},
		},
		{
			"name":        "save_glossary_term",
			"description": "Save a channel, streamer, anime, or custom word spelling to the TV's persistent voice dictionary (supports spelled-out terms and optional spoken pronunciation alias like 'Haquino' -> 'Rakin').",
			"parameters": map[string]any{
				"type": "OBJECT",
				"properties": map[string]any{
					"term":  map[string]any{"type": "STRING", "description": "Correct canonical spelling to save (e.g. 'Rakin', 'Frieren')"},
					"alias": map[string]any{"type": "STRING", "description": "Optional spoken/misheard phonetic form (e.g. 'Haquino')"},
				},
				"required": []string{"term"},
			},
		},
		{
			"name":        "remove_glossary_term",
			"description": "Remove a term from the TV's persistent voice dictionary.",
			"parameters": map[string]any{
				"type":       "OBJECT",
				"properties": map[string]any{"term": map[string]any{"type": "STRING"}},
				"required":   []string{"term"},
			},
		},
	}
}

func normalizePictureMode(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "filmmaker", "film_maker", "film maker":
		return "filmMaker"
	case "vivid", "vivo", "vívido":
		return "vivid"
	case "normal", "standard", "padrão", "padrao":
		return "normal"
	case "eco", "aps", "economia":
		return "eco"
	case "cinema", "filme", "movie":
		return "cinema"
	case "sports", "sport", "esportes", "esporte":
		return "sports"
	case "game", "jogo", "gamer", "ps5":
		return "game"
	case "expert1", "isf bright", "bright":
		return "expert1"
	case "expert2", "isf dark", "dark":
		return "expert2"
	default:
		return strings.TrimSpace(s)
	}
}

func normalizeEnergySaving(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "off", "desligado", "desligada", "nao", "não":
		return "off"
	case "auto", "automatico", "automático":
		return "auto"
	case "min", "minimo", "mínimo", "baixo":
		return "min"
	case "med", "medium", "medio", "médio":
		return "med"
	case "max", "maximo", "máximo", "alto":
		return "max"
	default:
		return strings.TrimSpace(s)
	}
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func anyToInt(v any, fallback int) int {
	switch t := v.(type) {
	case int:
		return t
	case int64:
		return int(t)
	case float64:
		return int(t)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(t)); err == nil {
			return n
		}
	}
	return fallback
}
