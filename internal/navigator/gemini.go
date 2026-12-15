package navigator

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"webos-mcp/internal/capture"
	"webos-mcp/internal/cdp"
	"webos-mcp/internal/input"
	"webos-mcp/internal/luna"
)

const decisionsEndpoint = "https://generativelanguage.googleapis.com/v1beta/decisions"

type StepTrace struct {
	Step       int     `json:"step"`
	Mode       string  `json:"mode"`
	DoneProb   float64 `json:"done_prob"`
	Action     string  `json:"action"`
	Detail     string  `json:"detail,omitempty"`
	Confidence float64 `json:"confidence,omitempty"`
	DecisionMs int64   `json:"decision_ms"`
}

type RunResult struct {
	Goal               string         `json:"goal"`
	Achieved           bool           `json:"achieved"`
	StepsExecuted      int            `json:"steps_executed"`
	TotalMs            int64          `json:"total_ms"`
	ForegroundApp      string         `json:"foreground_app"`
	Trace              []StepTrace    `json:"trace"`
	FinalScreenSummary string         `json:"final_screen_summary,omitempty"`
	FinalScreen        map[string]any `json:"final_screen,omitempty"`
	FinalJPEG          []byte         `json:"-"`
}

type Runner struct {
	luna    *luna.Client
	pointer *input.Pointer
	cdp     *cdp.Client
	http    *http.Client
}

func New(l *luna.Client, p *input.Pointer, c *cdp.Client) *Runner {
	return &Runner{
		luna:    l,
		pointer: p,
		cdp:     c,
		http:    &http.Client{Timeout: 12 * time.Second},
	}
}

type decisionResp struct {
	Answers map[string]struct {
		Type          string             `json:"type"`
		Noul          float64            `json:"noul"`
		Probability   float64            `json:"probability"`
		Choice        string             `json:"choice"`
		SelectedOpt   string             `json:"selected_option"`
		Probabilities map[string]float64 `json:"probabilities"`
		Confidence    float64            `json:"confidence"`
	} `json:"answers"`
	Error *struct {
		Code    any    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (r *Runner) callDecisions(ctx context.Context, apiKey string, inputPayload any, questions map[string]any) (*decisionResp, int64, error) {
	body := map[string]any{
		"model":     "gemini-decision-1",
		"input":     inputPayload,
		"questions": questions,
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, 0, err
	}

	t0 := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, decisionsEndpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", apiKey)

	resp, err := r.http.Do(req)
	if err != nil {
		return nil, time.Since(t0).Milliseconds(), fmt.Errorf("gemini decisions request failed: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	ms := time.Since(t0).Milliseconds()
	if err != nil {
		return nil, ms, err
	}

	var parsed decisionResp
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return nil, ms, fmt.Errorf("decode decisions response (HTTP %d): %w (%s)", resp.StatusCode, err, string(respBytes))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := string(respBytes)
		if parsed.Error != nil && parsed.Error.Message != "" {
			msg = parsed.Error.Message
		}
		return nil, ms, fmt.Errorf("gemini decisions HTTP %d: %s", resp.StatusCode, msg)
	}
	return &parsed, ms, nil
}

// DeeplinkApps lists webOS apps that support native content deep links and should use
// open_content / open_youtube / open_url instead of spending Gemini Decision API calls.
var DeeplinkApps = map[string]string{
	"youtube.leanback.v4":        "open_youtube or open_content(app='youtube', target=...)",
	"netflix":                    "open_content(app='netflix', target=...)",
	"amazon":                     "open_content(app='prime', target=...)",
	"com.disney.disneyplus-prod": "open_content(app='disney', target=...)",
	"com.wbd.stream":             "open_content(app='hbomax', target=...)",
	"com.webos.app.browser":      "open_url(url=...)",
	"com.webos.app.lgchannels":   "open_content(app='com.webos.app.lgchannels', target=...)",
}

// IsDeeplinkApp reports whether an app ID has native deep links (and returns the recommended tool hint).
func IsDeeplinkApp(appID string) (string, bool) {
	hint, ok := DeeplinkApps[strings.ToLower(strings.TrimSpace(appID))]
	return hint, ok
}

// Run executes an autonomous low-latency navigation loop on the TV using Gemini Decision 1
// (restricted strictly to non-deeplink apps).
func (r *Runner) Run(ctx context.Context, apiKey, goal, appID, searchText string, maxSteps int) (*RunResult, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, fmt.Errorf("gemini_api_key not configured on TV; set it in /var/lib/webos-mcp/config.json")
	}

	// Enforce non-deeplink-only policy before making any Gemini API calls.
	fgID := ""
	if fg, err := r.luna.GetForegroundApp(ctx); err == nil {
		fgID, _ = fg["appId"].(string)
	}
	targetApp := strings.TrimSpace(appID)
	if targetApp == "" {
		targetApp = fgID
	}
	if hint, isDL := IsDeeplinkApp(targetApp); isDL {
		return nil, fmt.Errorf("navigate_tv (Gemini Decision API) is disabled for deep-link app %q; use %s instead", targetApp, hint)
	}

	if maxSteps <= 0 {
		maxSteps = 8
	}
	if maxSteps > 12 {
		maxSteps = 12
	}

	started := time.Now()
	trace := make([]StepTrace, 0, maxSteps)
	history := make([]string, 0, maxSteps)
	typedSearch := false

	// Optional initial app launch
	if appID = strings.TrimSpace(appID); appID != "" && !strings.EqualFold(fgID, appID) {
		if _, err := r.luna.LaunchApp(ctx, appID, nil); err != nil {
			return nil, fmt.Errorf("launch %s: %w", appID, err)
		}
		history = append(history, "Launched app "+appID)
		select {
		case <-time.After(1800 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		fgID = appID
	}

	achieved := false
	finalSummary := ""

	for step := 1; step <= maxSteps; step++ {
		if fg, err := r.luna.GetForegroundApp(ctx); err == nil {
			if id, _ := fg["appId"].(string); id != "" {
				fgID = id
			}
		}
		if hint, isDL := IsDeeplinkApp(fgID); isDL {
			return nil, fmt.Errorf("navigate_tv stopped: foreground app %q supports deep links; use %s instead", fgID, hint)
		}

		// Try fast DOM path first (webOS WebAppMgr apps like Twitch, Disney+, HBO Max, Stremio, Crunchyroll)
		target, _, _ := r.cdp.FindPage(ctx, fgID)
		if target != nil {
			screen, err := r.cdp.ReadScreen(ctx, target)
			if err == nil {
				done, st, summary, nextActionErr := r.stepWebDOM(ctx, apiKey, goal, searchText, &typedSearch, target, screen, history, step)
				if nextActionErr != nil {
					return nil, nextActionErr
				}
				trace = append(trace, st)
				finalSummary = summary
				if done {
					achieved = true
					break
				}
				pageURL, _ := screen["url"].(string)
				history = append(history, fmt.Sprintf("Step %d: %s (%s) on %s", step, st.Action, st.Detail, pageURL))
				continue
			}
		}

		// Fallback: Native/HDMI multimodal path using fast 960x540 JPEG + Gemini Decision 1
		done, st, nextActionErr := r.stepScreenshot(ctx, apiKey, goal, searchText, &typedSearch, fgID, history, step)
		if nextActionErr != nil {
			return nil, nextActionErr
		}
		trace = append(trace, st)
		if done {
			achieved = true
			break
		}
		history = append(history, fmt.Sprintf("Step %d: %s", step, st.Action))
	}

	// Capture the final screen state so the calling agent can verify or continue immediately
	// without spending extra read_screen_text / take_screenshot round-trips.
	if fg, err := r.luna.GetForegroundApp(ctx); err == nil {
		if id, _ := fg["appId"].(string); id != "" {
			fgID = id
		}
	}
	var finalScreen map[string]any
	if target, _, _ := r.cdp.FindPage(ctx, fgID); target != nil {
		if sc, err := r.cdp.ReadScreen(ctx, target); err == nil {
			finalScreen = sc
		}
	}
	var finalJPEG []byte
	if !achieved || finalScreen == nil {
		if snap, err := capture.Screenshot(ctx, r.luna, 960, 68); err == nil {
			finalJPEG = snap.JPEG
		}
	}

	return &RunResult{
		Goal:               goal,
		Achieved:           achieved,
		StepsExecuted:      len(trace),
		TotalMs:            time.Since(started).Milliseconds(),
		ForegroundApp:      fgID,
		Trace:              trace,
		FinalScreenSummary: finalSummary,
		FinalScreen:        finalScreen,
		FinalJPEG:          finalJPEG,
	}, nil
}

func (r *Runner) stepWebDOM(
	ctx context.Context,
	apiKey, goal, searchText string,
	typedSearch *bool,
	target *cdp.Target,
	screen map[string]any,
	history []string,
	step int,
) (bool, StepTrace, string, error) {
	rawItems, _ := screen["items"].([]any)
	itemTexts := make([]string, 0, len(rawItems))
	criteria := make(map[string]string, 48)

	var sb strings.Builder
	sb.WriteString("TV App: " + target.Description + "\n")
	if u, _ := screen["url"].(string); u != "" {
		sb.WriteString("URL: " + u + "\n")
	}
	sb.WriteString("User Goal: " + goal + "\n")
	if searchText != "" {
		sb.WriteString("Search Text available to type: " + searchText + "\n")
	}
	if len(history) > 0 {
		sb.WriteString("Previous actions:\n- " + strings.Join(history, "\n- ") + "\n")
	}
	focusedIsInput := false
	if f, ok := screen["focused"].(map[string]any); ok && f != nil {
		ft, _ := f["text"].(string)
		ftag, _ := f["tag"].(string)
		frole, _ := f["role"].(string)
		sb.WriteString(fmt.Sprintf("Currently focused: <%s> %q\n", ftag, ft))
		if ftag == "input" || ftag == "textarea" || frole == "textbox" || frole == "searchbox" {
			focusedIsInput = true
		}
	}
	sb.WriteString("Visible clickable items:\n")

	limit := len(rawItems)
	if limit > 42 {
		limit = 42
	}
	for i := 0; i < limit; i++ {
		m, ok := rawItems[i].(map[string]any)
		if !ok {
			continue
		}
		txt, _ := m["text"].(string)
		if txt == "" {
			continue
		}
		tag, _ := m["tag"].(string)
		foc, _ := m["focused"].(bool)
		idx := len(itemTexts)
		itemTexts = append(itemTexts, txt)
		key := fmt.Sprintf("click_%02d", idx)
		desc := fmt.Sprintf("Click %q (%s)", txt, tag)
		if foc {
			desc += " [FOCUSED]"
		}
		criteria[key] = desc
		sb.WriteString(fmt.Sprintf("  %s: %s\n", key, desc))
	}
	if vt, _ := screen["visible_text"].(string); vt != "" {
		if len(vt) > 900 {
			vt = vt[:900]
		}
		sb.WriteString("Page text snippet: " + vt + "\n")
	}

	onSearchPage := false
	if u, _ := screen["url"].(string); strings.Contains(strings.ToLower(u), "search") {
		onSearchPage = true
	}
	hasInput, _ := screen["has_input"].(bool)
	if searchText != "" && !*typedSearch && (focusedIsInput || onSearchPage || hasInput) {
		criteria["type_search"] = fmt.Sprintf("Type %q into the search/text input or on-screen keyboard and submit", searchText)
	}
	criteria["btn_DOWN"] = "Press remote DOWN to scroll/reveal more items"
	criteria["btn_UP"] = "Press remote UP"
	criteria["btn_LEFT"] = "Press remote LEFT (e.g. open sidebar menu)"
	criteria["btn_RIGHT"] = "Press remote RIGHT"
	criteria["btn_ENTER"] = "Press remote ENTER on currently focused item"
	criteria["btn_BACK"] = "Press remote BACK to return to previous screen"
	criteria["btn_PLAY"] = "Press remote PLAY/PAUSE"

	questions := map[string]any{
		"done": map[string]any{
			"type":         "noul",
			"instructions": fmt.Sprintf("Based on the current TV screen, has the user's goal (%s) ALREADY been achieved (e.g. target stream/video/episode is open or playing)? Note: if a profile selection screen ('Quem está assistindo?' / 'Who's watching?') is shown, the goal is NOT achieved yet.", goal),
		},
		"action": map[string]any{
			"type":         "choice",
			"instructions": fmt.Sprintf("Choose the single best next action to accomplish: %s. PRIORITY: 0) If a profile selection screen ('Quem está assistindo?' / 'Who's watching?' / 'Select profile') is shown, ALWAYS immediately select the FIRST profile (click the first profile or press btn_ENTER) — never pick other profiles and never stop on the profile picker! 1) If the target show/channel/episode is ALREADY visible in clickable items, click it directly! 2) If you are on a Search page (URL contains 'search'), NEVER go back to Home/Início — choose type_search if available, or click/select the matching search result, or press RIGHT/DOWN to reach results. 3) Only click Search/Pesquisar if the target is not visible on the current page and you are NOT already on Search. 4) NEVER alternate back and forth between two tabs/buttons already in Previous actions.", goal),
			"criteria":     criteria,
		},
	}

	dresp, dms, err := r.callDecisions(ctx, apiKey, sb.String(), questions)
	if err != nil {
		return false, StepTrace{}, "", err
	}

	doneAns := dresp.Answers["done"]
	doneProb := doneAns.Noul
	if doneProb == 0 && doneAns.Probability > 0 {
		doneProb = doneAns.Probability
	}

	actAns := dresp.Answers["action"]
	choice := actAns.Choice
	if choice == "" {
		choice = actAns.SelectedOpt
	}

	summary := fmt.Sprintf("App %s (%d visible items)", target.Description, len(itemTexts))
	if doneProb >= 0.78 {
		return true, StepTrace{
			Step:       step,
			Mode:       "dom",
			DoneProb:   doneProb,
			Action:     "DONE",
			Confidence: doneAns.Confidence,
			DecisionMs: dms,
		}, summary, nil
	}

	detail := ""
	waitAfter := 550 * time.Millisecond

	switch {
	case strings.HasPrefix(choice, "click_"):
		idxStr := strings.TrimPrefix(choice, "click_")
		idx, _ := strconv.Atoi(idxStr)
		if idx >= 0 && idx < len(itemTexts) {
			txt := itemTexts[idx]
			detail = txt
			_, _ = r.cdp.ClickText(ctx, target, txt, 0)
			waitAfter = 650 * time.Millisecond
		}
	case choice == "type_search":
		detail = searchText
		*typedSearch = true
		if _, cerr := r.cdp.TypeText(ctx, target, searchText, true); cerr != nil {
			_, _ = r.luna.InsertText(ctx, searchText, true)
			time.Sleep(150 * time.Millisecond)
			_, _ = r.luna.SendEnterKey(ctx)
		}
		waitAfter = 1200 * time.Millisecond
	case strings.HasPrefix(choice, "btn_"):
		btn := strings.TrimPrefix(choice, "btn_")
		detail = btn
		_ = r.pointer.PressButton(ctx, btn)
		waitAfter = 450 * time.Millisecond
	}

	select {
	case <-time.After(waitAfter):
	case <-ctx.Done():
		return false, StepTrace{}, summary, ctx.Err()
	}

	return false, StepTrace{
		Step:       step,
		Mode:       "dom",
		DoneProb:   doneProb,
		Action:     choice,
		Detail:     detail,
		Confidence: actAns.Confidence,
		DecisionMs: dms,
	}, summary, nil
}

func (r *Runner) stepScreenshot(
	ctx context.Context,
	apiKey, goal, searchText string,
	typedSearch *bool,
	fgID string,
	history []string,
	step int,
) (bool, StepTrace, error) {
	snap, err := capture.Screenshot(ctx, r.luna, 960, 65)
	if err != nil {
		return false, StepTrace{}, err
	}

	prompt := fmt.Sprintf("TV App: %s\nUser Goal: %s\n", fgID, goal)
	if searchText != "" {
		prompt += "Search text to type if a search box is focused: " + searchText + "\n"
	}
	if len(history) > 0 {
		prompt += "Previous actions:\n- " + strings.Join(history, "\n- ") + "\n"
	}

	criteria := map[string]string{
		"btn_UP":    "Move highlight UP",
		"btn_DOWN":  "Move highlight DOWN",
		"btn_LEFT":  "Move highlight LEFT",
		"btn_RIGHT": "Move highlight RIGHT",
		"btn_ENTER": "Select/open the currently highlighted item",
		"btn_BACK":  "Go back to previous menu/screen",
		"btn_PLAY":  "Play or resume media",
	}
	if searchText != "" && !*typedSearch {
		criteria["type_search"] = fmt.Sprintf("Type %q into focused search input and press Enter", searchText)
	}

	inputBlocks := []map[string]any{
		{"type": "text", "text": prompt},
		{"type": "image", "data": base64.StdEncoding.EncodeToString(snap.JPEG), "mime_type": "image/jpeg"},
	}

	questions := map[string]any{
		"done": map[string]any{
			"type":         "noul",
			"instructions": fmt.Sprintf("Looking at this TV screenshot, has the user's goal (%s) ALREADY been achieved? Note: if a profile selection screen ('Quem está assistindo?' / 'Who's watching?') is shown, it is NOT achieved yet.", goal),
		},
		"action": map[string]any{
			"type":         "choice",
			"instructions": fmt.Sprintf("Choose the single best remote control button to move closer to: %s. If a profile selection screen ('Quem está assistindo?' / 'Who's watching?') is shown, ALWAYS immediately select the FIRST (leftmost) profile (press btn_ENTER if highlighted, or btn_LEFT then btn_ENTER).", goal),
			"criteria":     criteria,
		},
	}

	dresp, dms, err := r.callDecisions(ctx, apiKey, inputBlocks, questions)
	if err != nil {
		return false, StepTrace{}, err
	}

	doneAns := dresp.Answers["done"]
	doneProb := doneAns.Noul
	if doneProb == 0 && doneAns.Probability > 0 {
		doneProb = doneAns.Probability
	}

	actAns := dresp.Answers["action"]
	choice := actAns.Choice
	if choice == "" {
		choice = actAns.SelectedOpt
	}

	if doneProb >= 0.78 {
		return true, StepTrace{
			Step:       step,
			Mode:       "vision",
			DoneProb:   doneProb,
			Action:     "DONE",
			Confidence: doneAns.Confidence,
			DecisionMs: dms,
		}, nil
	}

	detail := ""
	if choice == "type_search" {
		detail = searchText
		*typedSearch = true
		_, _ = r.luna.InsertText(ctx, searchText, true)
		time.Sleep(150 * time.Millisecond)
		_, _ = r.luna.SendEnterKey(ctx)
	} else if strings.HasPrefix(choice, "btn_") {
		btn := strings.TrimPrefix(choice, "btn_")
		detail = btn
		_ = r.pointer.PressButton(ctx, btn)
	}

	select {
	case <-time.After(500 * time.Millisecond):
	case <-ctx.Done():
		return false, StepTrace{}, ctx.Err()
	}

	return false, StepTrace{
		Step:       step,
		Mode:       "vision",
		DoneProb:   doneProb,
		Action:     choice,
		Detail:     detail,
		Confidence: actAns.Confidence,
		DecisionMs: dms,
	}, nil
}
