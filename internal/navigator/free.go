package navigator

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

	"webos-mcp/internal/capture"
	"webos-mcp/internal/cdp"
)

const freeFlashModel = "gemini-3.5-flash-lite"

// RunFree executes a $0 multi-step navigation pipeline inside non-deeplink webOS apps:
//   - Tier 1 (0 LLM calls, ~100-900ms): automatic first-profile bypass, direct visible-item
//     click on Home/Followed/Continue Watching, and direct SPA route jumps for Stremio,
//     Crunchyroll, and Twitch.
//   - Tier 2 ($0 free-tier Gemini 3.5 Flash-Lite): compact JSON DOM/vision action loop for
//     remaining clicks (e.g. picking a specific episode or live stream).
func (r *Runner) RunFree(ctx context.Context, flashAPIKey, goal, appID, searchText string, maxSteps int) (*RunResult, error) {
	if strings.TrimSpace(flashAPIKey) == "" {
		return nil, fmt.Errorf("gemini_flash_api_key not configured on TV")
	}

	fgID := ""
	if fg, err := r.luna.GetForegroundApp(ctx); err == nil {
		fgID, _ = fg["appId"].(string)
	}
	targetApp := strings.TrimSpace(appID)
	if targetApp == "" {
		targetApp = fgID
	}
	if hint, isDL := IsDeeplinkApp(targetApp); isDL {
		return nil, fmt.Errorf("navigate_tv is disabled for deep-link app %q; use %s instead", targetApp, hint)
	}

	if maxSteps <= 0 {
		maxSteps = 4
	}
	if maxSteps > 6 {
		maxSteps = 6
	}

	// Hard cap navigation budget so voice commands never feel frozen/stuck.
	navCtx, navCancel := context.WithTimeout(ctx, 30*time.Second)
	defer navCancel()
	ctx = navCtx

	started := time.Now()
	trace := make([]StepTrace, 0, maxSteps+3)
	history := make([]string, 0, maxSteps+3)
	typedSearch := false

	// Launch target app if not already in foreground, then wait for real SPA hydration.
	if appID = strings.TrimSpace(appID); appID != "" && !strings.EqualFold(fgID, appID) {
		if _, err := r.luna.LaunchApp(ctx, appID, nil); err != nil {
			return nil, fmt.Errorf("launch %s: %w", appID, err)
		}
		history = append(history, "Launched app "+appID)
		fgID = appID
		r.waitForWebAppReady(ctx, fgID, 7500*time.Millisecond)
	} else if appID != "" {
		// Even if app is already foreground, ensure it finished redirecting off file:// splash.
		r.waitForWebAppReady(ctx, fgID, 4000*time.Millisecond)
	}

	stepNum := 0
	achieved := false
	finalSummary := ""

	// --- TIER 1: Deterministic 0-LLM Fast-Paths ($0, 0 API calls) ---
	if target, _, _ := r.cdp.FindPage(ctx, fgID); target != nil {
		// 1a. Auto-select first profile immediately if a profile picker is shown.
		if picked, profName, err := r.cdp.TrySelectFirstProfile(ctx, target); err == nil && picked {
			stepNum++
			trace = append(trace, StepTrace{
				Step:   stepNum,
				Mode:   "free-local",
				Action: "auto_first_profile",
				Detail: profName,
			})
			history = append(history, fmt.Sprintf("Step %d: auto-selected first profile (%s)", stepNum, profName))
			sleepCtx(ctx, 2200*time.Millisecond)
		}

		// 1b. If we have a specific target name, check if it's already visible right on Home/Followed!
		needle := strings.TrimSpace(searchText)
		if needle != "" {
			if screen, err := r.cdp.ReadScreen(ctx, target); err == nil {
				if matchTxt := findDirectVisibleMatch(screen, needle); matchTxt != "" {
					stepNum++
					_, _ = r.cdp.ClickText(ctx, target, matchTxt, 0)
					trace = append(trace, StepTrace{
						Step:   stepNum,
						Mode:   "free-local",
						Action: "direct_click",
						Detail: matchTxt,
					})
					history = append(history, fmt.Sprintf("Step %d: direct_click (%s) on Home", stepNum, matchTxt))
					sleepCtx(ctx, 1200*time.Millisecond)
					// On Twitch, clicking a live streamer card directly opens the stream!
					if strings.EqualFold(fgID, "tv.twitch.tv.starshot.lg") {
						achieved = true
					} else if strings.EqualFold(fgID, "com.crunchyroll.webapp") {
						if played, btnLabel := r.tryClickCrunchyrollPlay(ctx, target, goal); played {
							stepNum++
							trace = append(trace, StepTrace{Step: stepNum, Mode: "free-local", Action: "crunchyroll_play", Detail: btnLabel})
							achieved = true
						}
					}
				} else if jumped, doneNow, detail := r.trySPARouteSearch(ctx, fgID, target, screen, needle, goal); jumped {
					// 1c. Not visible on Home -> jump straight to app's SPA channel/search route ($0, 0 LLM calls).
					typedSearch = true
					stepNum++
					trace = append(trace, StepTrace{
						Step:   stepNum,
						Mode:   "free-local",
						Action: "spa_search",
						Detail: detail,
					})
					history = append(history, fmt.Sprintf("Step %d: spa_search (%s)", stepNum, detail))
					if doneNow {
						achieved = true
						finalSummary = detail
					} else {
						sleepCtx(ctx, 1100*time.Millisecond)
					}
				}
			}
		}
	}

	// --- TIER 2: Free Gemini 3.5 Flash-Lite DOM/Vision Loop ($0) ---
	for i := 0; !achieved && i < maxSteps; i++ {
		if fg, err := r.luna.GetForegroundApp(ctx); err == nil {
			if id, _ := fg["appId"].(string); id != "" && id != "amazon.alexapr" && id != "org.webosbrew.mcp.overlay" {
				fgID = id
			}
		}
		if hint, isDL := IsDeeplinkApp(fgID); isDL {
			return nil, fmt.Errorf("navigate_tv stopped: foreground app %q supports deep links; use %s instead", fgID, hint)
		}

		target, _, _ := r.cdp.FindPage(ctx, fgID)
		if target != nil {
			// Re-check profile picker in case app hydrated late after cold launch.
			if picked, profName, err := r.cdp.TrySelectFirstProfile(ctx, target); err == nil && picked {
				stepNum++
				trace = append(trace, StepTrace{
					Step:   stepNum,
					Mode:   "free-local",
					Action: "auto_first_profile",
					Detail: profName,
				})
				history = append(history, fmt.Sprintf("Step %d: auto-selected first profile (%s)", stepNum, profName))
				sleepCtx(ctx, 1200*time.Millisecond)
				continue
			}

			screen, err := r.cdp.ReadScreen(ctx, target)
			if err == nil {
				stepNum++
				done, st, summary, nextErr := r.stepFreeWebDOM(ctx, flashAPIKey, goal, searchText, &typedSearch, target, screen, history, stepNum)
				if nextErr != nil {
					return nil, nextErr
				}
				trace = append(trace, st)
				finalSummary = summary
				if done {
					achieved = true
					break
				}
				pageURL, _ := screen["url"].(string)
				history = append(history, fmt.Sprintf("Step %d: %s (%s) on %s", stepNum, st.Action, st.Detail, pageURL))
				continue
			}
		}

		// Native/non-DOM fallback using free Gemini 3.5 Flash-Lite + fast 960x540 screenshot.
		stepNum++
		done, st, nextErr := r.stepFreeScreenshot(ctx, flashAPIKey, goal, searchText, &typedSearch, fgID, history, stepNum)
		if nextErr != nil {
			return nil, nextErr
		}
		trace = append(trace, st)
		if done {
			achieved = true
			break
		}
		history = append(history, fmt.Sprintf("Step %d: %s", stepNum, st.Action))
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

func (r *Runner) waitForWebAppReady(ctx context.Context, appID string, maxWait time.Duration) {
	deadline := time.Now().Add(maxWait)
	needsHTTPOrigin := strings.EqualFold(appID, "tv.twitch.tv.starshot.lg") || strings.EqualFold(appID, "com.crunchyroll.webapp")
	sleepCtx(ctx, 600*time.Millisecond)
	for time.Now().Before(deadline) {
		if target, _, _ := r.cdp.FindPage(ctx, appID); target != nil {
			if needsHTTPOrigin && strings.HasPrefix(strings.ToLower(target.URL), "file://") {
				sleepCtx(ctx, 350*time.Millisecond)
				continue
			}
			if sc, err := r.cdp.ReadScreen(ctx, target); err == nil {
				vt, _ := sc["visible_text"].(string)
				cnt, _ := sc["item_count"].(float64)
				if cnt > 0 || len(strings.TrimSpace(vt)) > 15 {
					return
				}
			}
		}
		sleepCtx(ctx, 350*time.Millisecond)
	}
}

func findDirectVisibleMatch(screen map[string]any, needle string) string {
	n := strings.ToLower(strings.TrimSpace(needle))
	if len(n) < 2 {
		return ""
	}
	rawItems, _ := screen["items"].([]any)
	best := ""
	bestLen := 9999
	fuzzyBest := ""
	fuzzyScore := 0.0
	nPhon := ptPhoneticFold(n)

	for _, it := range rawItems {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		txt, _ := m["text"].(string)
		low := strings.ToLower(strings.TrimSpace(txt))
		if low == "" || len(low) > 90 {
			continue
		}
		// Skip search hint prompts like 'Diga "Procure One Piece"' or placeholder text
		if strings.Contains(low, "procure ") || strings.Contains(low, "diga ") || strings.Contains(low, "search for") || strings.Contains(low, "séries, filmes") {
			continue
		}
		if strings.Contains(low, n) && len(low) < bestLen {
			best = txt
			bestLen = len(low)
			continue
		}
		// Phonetic fuzzy fallback for single/short channel or show names (e.g. "haquino"/"raquinn" -> "Rakin")
		if len(low) <= 32 {
			for _, w := range strings.Fields(low) {
				if len(w) < 3 {
					continue
				}
				sc := similarity(nPhon, ptPhoneticFold(w))
				if sc >= 0.72 && sc > fuzzyScore {
					fuzzyScore = sc
					fuzzyBest = txt
				}
			}
		}
	}
	if best != "" {
		return best
	}
	return fuzzyBest
}

func ptPhoneticFold(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "qu", "k")
	s = strings.ReplaceAll(s, "ck", "k")
	s = strings.ReplaceAll(s, "c", "k")
	if strings.HasPrefix(s, "h") {
		s = "r" + s[1:]
	}
	s = strings.ReplaceAll(s, "rr", "r")
	s = strings.ReplaceAll(s, "nn", "n")
	if strings.HasSuffix(s, "m") {
		s = s[:len(s)-1] + "n"
	}
	return s
}

func similarity(a, b string) float64 {
	ra, rb := []rune(a), []rune(b)
	la, lb := len(ra), len(rb)
	if la == 0 || lb == 0 {
		return 0
	}
	prev := make([]int, lb+1)
	cur := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		cur[0] = i
		for j := 1; j <= lb; j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			del := prev[j] + 1
			ins := cur[j-1] + 1
			sub := prev[j-1] + cost
			m := del
			if ins < m {
				m = ins
			}
			if sub < m {
				m = sub
			}
			cur[j] = m
		}
		prev, cur = cur, prev
	}
	maxLen := la
	if lb > maxLen {
		maxLen = lb
	}
	return 1.0 - float64(prev[lb])/float64(maxLen)
}

func (r *Runner) trySPARouteSearch(ctx context.Context, appID string, target *cdp.Target, screen map[string]any, query, goal string) (jumped bool, achieved bool, detail string) {
	curURL, _ := screen["url"].(string)
	switch strings.ToLower(appID) {
	case "io.strem.tv":
		hash := "#/search?search=" + url.QueryEscape(query)
		if err := r.cdp.NavigateURL(ctx, target, hash); err == nil {
			return true, false, "stremio " + hash
		}
	case "com.crunchyroll.webapp":
		// Never use hard Page.navigate on Crunchyroll (reboots SPA and loses profile session!).
		// Instead open sidebar (LEFT) -> click "Busca" -> focus input (RIGHT+ENTER) -> IME insertText.
		if !strings.Contains(strings.ToLower(curURL), "/search") {
			clickedBusca := false
			for attempt := 0; attempt < 2 && !clickedBusca; attempt++ {
				for _, label := range []string{"Busca", "Pesquisar", "Search"} {
					if info, err := r.cdp.ClickText(ctx, target, label, 0); err == nil {
						if found, _ := info["found"].(bool); found {
							clickedBusca = true
							break
						}
					}
				}
				if !clickedBusca {
					_ = r.pointer.PressButton(ctx, "LEFT")
					sleepCtx(ctx, 500*time.Millisecond)
				}
			}
			if !clickedBusca {
				return false, false, ""
			}
			sleepCtx(ctx, 1100*time.Millisecond)
		}
		// Focus the search <input> via RIGHT + ENTER (verified on webOS 25 Crunchyroll) and type via webOS IME!
		_ = r.pointer.PressButton(ctx, "RIGHT")
		sleepCtx(ctx, 180*time.Millisecond)
		_ = r.pointer.PressButton(ctx, "ENTER")
		sleepCtx(ctx, 350*time.Millisecond)
		if _, err := r.luna.InsertText(ctx, query, true); err == nil {
			sleepCtx(ctx, 150*time.Millisecond)
			_, _ = r.luna.SendEnterKey(ctx)
		} else {
			_, _ = r.cdp.TypeText(ctx, target, query, true)
		}
		sleepCtx(ctx, 1800*time.Millisecond)

		// Click the matching anime card directly from search results (0 LLM calls).
		if resScreen, err := r.cdp.ReadScreen(ctx, target); err == nil {
			if matchTxt := findDirectVisibleMatch(resScreen, query); matchTxt != "" {
				_, _ = r.cdp.ClickText(ctx, target, matchTxt, 0)
				sleepCtx(ctx, 1800*time.Millisecond)
				if played, btnLabel := r.tryClickCrunchyrollPlay(ctx, target, goal); played {
					return true, true, "crunchyroll " + matchTxt + " -> " + btnLabel
				}
				return true, false, "crunchyroll opened " + matchTxt
			}
		}
		return true, false, "crunchyroll search " + query
	case "tv.twitch.tv.starshot.lg":
		// Instant 0-LLM direct Twitch channel navigation via SPA origin/<slug>!
		if u, err := url.Parse(curURL); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
			origin := u.Scheme + "://" + u.Host
			if slug := twitchChannelSlug(query); slug != "" {
				dest := origin + "/" + slug
				if strings.EqualFold(strings.TrimRight(curURL, "/"), dest) {
					return true, true, "already on twitch/" + slug
				}
				if err := r.cdp.NavigateURL(ctx, target, dest); err == nil {
					sleepCtx(ctx, 1400*time.Millisecond)
					// Verify we didn't hit a channel-not-found page before declaring instant success.
					if sc, serr := r.cdp.ReadScreen(ctx, target); serr == nil {
						vt := strings.ToLower(fmt.Sprintf("%v", sc["visible_text"]))
						if !strings.Contains(vt, "não existe") && !strings.Contains(vt, "not available") && !strings.Contains(vt, "page not found") && !strings.Contains(vt, "não encontrado") {
							return true, true, "twitch direct /" + slug
						}
					} else {
						return true, true, "twitch direct /" + slug
					}
				}
			}
			// Fallback: jump directly to Twitch /search page and type query.
			if !strings.Contains(strings.ToLower(curURL), "/search") {
				_ = r.cdp.NavigateURL(ctx, target, origin+"/search")
				sleepCtx(ctx, 1000*time.Millisecond)
			}
			if _, terr := r.cdp.TypeText(ctx, target, query, true); terr == nil {
				return true, false, "twitch search " + query
			}
		}
		// Legacy sidebar click fallback
		for _, label := range []string{"Pesquisar", "Search", "Buscar"} {
			if info, err := r.cdp.ClickText(ctx, target, label, 0); err == nil {
				if found, _ := info["found"].(bool); found {
					sleepCtx(ctx, 800*time.Millisecond)
					if _, terr := r.cdp.TypeText(ctx, target, query, true); terr == nil {
						return true, false, "twitch search " + query
					}
					break
				}
			}
		}
	}
	return false, false, ""
}

func (r *Runner) tryClickCrunchyrollPlay(ctx context.Context, target *cdp.Target, goal string) (bool, string) {
	// If user asked for a specific episode number (e.g. "episodio 500"), let Tier 2 pick from EPISÓDIOS.
	gLow := strings.ToLower(goal)
	if strings.Contains(gLow, "episódio ") || strings.Contains(gLow, "episodio ") || strings.Contains(gLow, "episode ") {
		for _, ch := range gLow {
			if ch >= '0' && ch <= '9' {
				return false, ""
			}
		}
	}
	sc, err := r.cdp.ReadScreen(ctx, target)
	if err != nil {
		return false, ""
	}
	rawItems, _ := sc["items"].([]any)
	for _, it := range rawItems {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		txt, _ := m["text"].(string)
		low := strings.ToLower(strings.TrimSpace(txt))
		if low == "" || len(low) > 40 {
			continue
		}
		if strings.HasPrefix(low, "continuar") || strings.HasPrefix(low, "começar") || strings.HasPrefix(low, "comecar") ||
			strings.HasPrefix(low, "assistir") || strings.HasPrefix(low, "reproduzir") ||
			strings.HasPrefix(low, "start watching") || strings.HasPrefix(low, "resume") || strings.HasPrefix(low, "watch") {
			if info, cerr := r.cdp.ClickText(ctx, target, txt, 0); cerr == nil {
				if found, _ := info["found"].(bool); found {
					return true, txt
				}
			}
		}
	}
	return false, ""
}

func twitchChannelSlug(q string) string {
	s := strings.ToLower(strings.TrimSpace(q))
	// Strip Portuguese filler words if the LLM accidentally included them
	for _, prefix := range []string{"live do ", "live da ", "live de ", "canal do ", "canal da ", "canal de ", "stream do ", "stream da ", "streamer "} {
		s = strings.TrimPrefix(s, prefix)
	}
	s = strings.TrimSpace(s)
	// Strip common Portuguese accents for clean Twitch username slugs
	repl := strings.NewReplacer(
		"á", "a", "à", "a", "â", "a", "ã", "a",
		"é", "e", "ê", "e",
		"í", "i",
		"ó", "o", "ô", "o", "õ", "o",
		"ú", "u", "ç", "c",
	)
	s = repl.Replace(s)
	if strings.Contains(s, " ") {
		// Multi-word queries (e.g. "loud coringa" -> "loud_coringa" isn't guaranteed; let search handle spaces)
		return ""
	}
	var out strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			out.WriteRune(r)
		}
	}
	slug := out.String()
	if len(slug) < 2 || len(slug) > 25 {
		return ""
	}
	return slug
}

type freeStepChoice struct {
	Done   bool   `json:"done"`
	Action string `json:"action"`
	Reason string `json:"reason"`
}

func (r *Runner) callFreeFlashChoice(ctx context.Context, apiKey string, parts []map[string]any) (*freeStepChoice, int64, error) {
	endpoint := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent", freeFlashModel)
	reqBody := map[string]any{
		"contents": []map[string]any{
			{"role": "user", "parts": parts},
		},
		"generationConfig": map[string]any{
			"temperature":      0.0,
			"responseMimeType": "application/json",
			"thinkingConfig": map[string]any{
				"thinkingLevel": "MINIMAL",
			},
		},
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return nil, 0, err
	}

	t0 := time.Now()
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-goog-api-key", apiKey)

		resp, err := r.http.Do(req)
		if err != nil {
			return nil, time.Since(t0).Milliseconds(), err
		}
		bodyBytes, rerr := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
		_ = resp.Body.Close()
		if rerr != nil {
			return nil, time.Since(t0).Milliseconds(), rerr
		}
		if resp.StatusCode == 503 || resp.StatusCode == 429 {
			lastErr = fmt.Errorf("free flash HTTP %d", resp.StatusCode)
			if attempt == 0 {
				sleepCtx(ctx, 700*time.Millisecond)
				continue
			}
			return nil, time.Since(t0).Milliseconds(), lastErr
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, time.Since(t0).Milliseconds(), fmt.Errorf("free flash HTTP %d: %s", resp.StatusCode, string(bodyBytes))
		}

		var envelope struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text    string `json:"text"`
						Thought bool   `json:"thought"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
		}
		if err := json.Unmarshal(bodyBytes, &envelope); err != nil {
			return nil, time.Since(t0).Milliseconds(), err
		}
		txt := ""
		if len(envelope.Candidates) > 0 {
			for _, p := range envelope.Candidates[0].Content.Parts {
				if !p.Thought && strings.TrimSpace(p.Text) != "" {
					txt += p.Text
				}
			}
		}
		txt = strings.TrimSpace(txt)
		txt = strings.TrimPrefix(txt, "```json")
		txt = strings.TrimPrefix(txt, "```")
		txt = strings.TrimSuffix(txt, "```")
		txt = strings.TrimSpace(txt)

		var choice freeStepChoice
		if err := json.Unmarshal([]byte(txt), &choice); err != nil {
			return nil, time.Since(t0).Milliseconds(), fmt.Errorf("decode free step JSON (%s): %w", txt, err)
		}
		return &choice, time.Since(t0).Milliseconds(), nil
	}
	return nil, time.Since(t0).Milliseconds(), lastErr
}

func (r *Runner) stepFreeWebDOM(
	ctx context.Context,
	flashAPIKey, goal, searchText string,
	typedSearch *bool,
	target *cdp.Target,
	screen map[string]any,
	history []string,
	step int,
) (bool, StepTrace, string, error) {
	rawItems, _ := screen["items"].([]any)
	itemTexts := make([]string, 0, len(rawItems))

	var sb strings.Builder
	sb.WriteString("You are navigating a Smart TV web app to achieve: " + goal + "\n")
	sb.WriteString("App: " + target.Description + "\n")
	if u, _ := screen["url"].(string); u != "" {
		sb.WriteString("URL: " + u + "\n")
	}
	if searchText != "" {
		sb.WriteString("Search text: " + searchText + "\n")
	}
	if len(history) > 0 {
		sb.WriteString("Previous actions:\n- " + strings.Join(history, "\n- ") + "\n")
	}

	focusedIsInput := false
	if f, ok := screen["focused"].(map[string]any); ok && f != nil {
		ft, _ := f["text"].(string)
		ftag, _ := f["tag"].(string)
		frole, _ := f["role"].(string)
		sb.WriteString(fmt.Sprintf("Focused: <%s> %q\n", ftag, ft))
		if ftag == "input" || ftag == "textarea" || frole == "textbox" || frole == "searchbox" {
			focusedIsInput = true
		}
	}

	sb.WriteString("Allowed actions:\n")
	limit := len(rawItems)
	if limit > 38 {
		limit = 38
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
		line := fmt.Sprintf("  click_%02d: Click %q (%s)", idx, txt, tag)
		if foc {
			line += " [FOCUSED]"
		}
		sb.WriteString(line + "\n")
	}

	onSearchPage := false
	if u, _ := screen["url"].(string); strings.Contains(strings.ToLower(u), "search") {
		onSearchPage = true
	}
	hasInput, _ := screen["has_input"].(bool)
	if searchText != "" && !*typedSearch && (focusedIsInput || onSearchPage || hasInput) {
		sb.WriteString(fmt.Sprintf("  type_search: Type %q and submit\n", searchText))
	}
	sb.WriteString("  btn_DOWN, btn_UP, btn_LEFT, btn_RIGHT, btn_ENTER, btn_BACK, btn_PLAY\n")

	if vt, _ := screen["visible_text"].(string); vt != "" {
		if len(vt) > 700 {
			vt = vt[:700]
		}
		sb.WriteString("Visible text: " + vt + "\n")
	}

	sb.WriteString(`Rules:
0) If a profile picker ("Quem está assistindo?" / "Who's watching?") is shown, done=false and pick the FIRST profile immediately.
1) If the target video/stream/episode is ALREADY open or playing, return {"done": true, "action": "DONE", "reason": "..."}.
2) If the target show/channel/episode or a Play/Assistir/Continuar button is visible in click_XX, click it directly!
3) On a Search page, NEVER click Home/Início — pick type_search or click/navigate to the matching result.
4) NEVER repeat an action that did not change the page or alternate between two tabs.
Respond ONLY with JSON: {"done": false, "action": "<one allowed action>", "reason": "<brief>"}`)

	ans, ms, err := r.callFreeFlashChoice(ctx, flashAPIKey, []map[string]any{{"text": sb.String()}})
	if err != nil {
		return false, StepTrace{}, "", err
	}

	summary := fmt.Sprintf("App %s (%d items)", target.Description, len(itemTexts))
	if ans.Done || strings.EqualFold(ans.Action, "DONE") {
		return true, StepTrace{
			Step:       step,
			Mode:       "free-dom",
			DoneProb:   1,
			Action:     "DONE",
			Detail:     ans.Reason,
			DecisionMs: ms,
		}, summary, nil
	}

	choice := strings.TrimSpace(ans.Action)
	detail := ""
	waitAfter := 550 * time.Millisecond

	switch {
	case strings.HasPrefix(choice, "click_"):
		idx, _ := strconv.Atoi(strings.TrimPrefix(choice, "click_"))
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
		waitAfter = 1100 * time.Millisecond
	case strings.HasPrefix(choice, "btn_"):
		btn := strings.TrimPrefix(choice, "btn_")
		detail = btn
		_ = r.pointer.PressButton(ctx, btn)
		waitAfter = 450 * time.Millisecond
	}

	sleepCtx(ctx, waitAfter)
	return false, StepTrace{
		Step:       step,
		Mode:       "free-dom",
		Action:     choice,
		Detail:     detail,
		DecisionMs: ms,
	}, summary, nil
}

func (r *Runner) stepFreeScreenshot(
	ctx context.Context,
	flashAPIKey, goal, searchText string,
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
	if searchText != "" && !*typedSearch {
		prompt += "Search text available for type_search if a search box is focused: " + searchText + "\n"
	}
	if len(history) > 0 {
		prompt += "Previous actions:\n- " + strings.Join(history, "\n- ") + "\n"
	}
	prompt += `Allowed actions: btn_UP, btn_DOWN, btn_LEFT, btn_RIGHT, btn_ENTER, btn_BACK, btn_PLAY, type_search, DONE.
If a profile picker ("Quem está assistindo?" / "Who's watching?") is shown, ALWAYS select the FIRST (leftmost) profile immediately (done=false).
Respond ONLY with JSON: {"done": false, "action": "<allowed>", "reason": "<brief>"}`

	parts := []map[string]any{
		{"text": prompt},
		{"inlineData": map[string]any{"mimeType": "image/jpeg", "data": base64.StdEncoding.EncodeToString(snap.JPEG)}},
	}

	ans, ms, err := r.callFreeFlashChoice(ctx, flashAPIKey, parts)
	if err != nil {
		return false, StepTrace{}, err
	}
	if ans.Done || strings.EqualFold(ans.Action, "DONE") {
		return true, StepTrace{
			Step:       step,
			Mode:       "free-vision",
			DoneProb:   1,
			Action:     "DONE",
			Detail:     ans.Reason,
			DecisionMs: ms,
		}, nil
	}

	choice := strings.TrimSpace(ans.Action)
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

	sleepCtx(ctx, 500*time.Millisecond)
	return false, StepTrace{
		Step:       step,
		Mode:       "free-vision",
		Action:     choice,
		Detail:     detail,
		DecisionMs: ms,
	}, nil
}

func sleepCtx(ctx context.Context, d time.Duration) {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}
