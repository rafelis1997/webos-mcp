package cdp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const defaultEndpoint = "http://127.0.0.1:9998"

type Target struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	Title                string `json:"title"`
	Description          string `json:"description"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

type Client struct {
	Endpoint string
	http     *http.Client
}

func New() *Client {
	return &Client{
		Endpoint: defaultEndpoint,
		http:     &http.Client{Timeout: 3 * time.Second},
	}
}

func (c *Client) ListPages(ctx context.Context) ([]Target, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Endpoint+"/json", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var all []Target
	if err := json.NewDecoder(resp.Body).Decode(&all); err != nil {
		return nil, err
	}
	pages := make([]Target, 0, len(all))
	for _, t := range all {
		if t.Type == "page" && t.WebSocketDebuggerURL != "" {
			pages = append(pages, t)
		}
	}
	return pages, nil
}

// FindPage returns the CDP page target matching foregroundAppID (or nil if foreground app is native/non-web).
func (c *Client) FindPage(ctx context.Context, foregroundAppID string) (*Target, []Target, error) {
	pages, err := c.ListPages(ctx)
	if err != nil {
		return nil, nil, err
	}
	if foregroundAppID != "" {
		for i := range pages {
			if strings.EqualFold(pages[i].Description, foregroundAppID) {
				return &pages[i], pages, nil
			}
		}
		// Foreground app is not a webOS WebAppMgr page (e.g. native Netflix/YouTube, Flutter Home, or HDMI)
		return nil, pages, nil
	}
	if len(pages) > 0 {
		return &pages[0], pages, nil
	}
	return nil, pages, nil
}

type cdpReq struct {
	ID     int            `json:"id"`
	Method string         `json:"method"`
	Params map[string]any `json:"params,omitempty"`
}

type cdpResp struct {
	ID     int             `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type session struct {
	conn   *websocket.Conn
	nextID int
}

func dial(ctx context.Context, wsURL string) (*session, error) {
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(4 * 1024 * 1024)
	return &session{conn: conn}, nil
}

func (s *session) close() {
	_ = s.conn.Close(websocket.StatusNormalClosure, "")
}

func (s *session) call(ctx context.Context, method string, params map[string]any) (json.RawMessage, error) {
	s.nextID++
	id := s.nextID
	if err := wsjson.Write(ctx, s.conn, cdpReq{ID: id, Method: method, Params: params}); err != nil {
		return nil, err
	}
	for {
		var resp cdpResp
		if err := wsjson.Read(ctx, s.conn, &resp); err != nil {
			return nil, err
		}
		if resp.ID != id {
			continue // ignore async CDP events
		}
		if resp.Error != nil {
			return nil, fmt.Errorf("cdp %s error %d: %s", method, resp.Error.Code, resp.Error.Message)
		}
		return resp.Result, nil
	}
}

func (s *session) evalJSON(ctx context.Context, expr string) (map[string]any, error) {
	raw, err := s.call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
		"awaitPromise":  false,
	})
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, err
	}
	if envelope.ExceptionDetails != nil {
		return nil, fmt.Errorf("js exception: %s", envelope.ExceptionDetails.Text)
	}
	var out map[string]any
	if err := json.Unmarshal(envelope.Result.Value, &out); err != nil {
		return nil, fmt.Errorf("decode eval value: %w", err)
	}
	return out, nil
}

const readScreenJS = `(() => {
  const vw = window.innerWidth || 1920;
  const vh = window.innerHeight || 1080;
  const norm = s => (s || "").replace(/\s+/g, " ").trim();
  const getLabel = el => {
    if (!el) return "";
    const direct = norm(
      (el.getAttribute && (el.getAttribute("aria-label") || el.getAttribute("title") || el.getAttribute("alt") || el.getAttribute("placeholder"))) ||
      (typeof el.value === "string" && /^(INPUT|TEXTAREA)$/i.test(el.tagName) ? el.value : "") ||
      el.innerText || el.textContent || ""
    );
    if (direct) return direct.slice(0, 140);
    if (el.querySelector) {
      const sub = el.querySelector("img[alt], [aria-label], [title]");
      if (sub) {
        const sl = norm(sub.getAttribute("alt") || sub.getAttribute("aria-label") || sub.getAttribute("title") || "");
        if (sl) return sl.slice(0, 140);
      }
    }
    if (/^(INPUT|TEXTAREA)$/i.test(el.tagName)) return "[Input]";
    return "";
  };
  const active = document.activeElement;
  let focused = null;
  if (active && active !== document.body) {
    const r = active.getBoundingClientRect();
    focused = {
      tag: active.tagName.toLowerCase(),
      role: active.getAttribute("role") || "",
      text: getLabel(active),
      x: Math.round(r.left + r.width / 2),
      y: Math.round(r.top + r.height / 2)
    };
  }

  const selector = 'a, button, [role="button"], [role="link"], [role="menuitem"], [role="tab"], [tabindex], input, textarea, [data-a-target], [data-t], [data-testid], img[alt], h1, h2, h3';
  const nodes = Array.from(document.querySelectorAll(selector));
  const seen = new Set();
  const items = [];
  for (const el of nodes) {
    const r = el.getBoundingClientRect();
    if (r.width < 8 || r.height < 8) continue;
    if (r.bottom < 0 || r.top > vh + 40 || r.right < 0 || r.left > vw + 40) continue;
    const style = window.getComputedStyle(el);
    if (style.visibility === "hidden" || style.display === "none" || parseFloat(style.opacity) === 0) continue;
    const text = getLabel(el);
    if (!text) continue;
    const key = text.toLowerCase() + "|" + Math.round(r.left/40) + "|" + Math.round(r.top/40);
    if (seen.has(key)) continue;
    seen.add(key);
    items.push({
      text,
      tag: el.tagName.toLowerCase(),
      role: el.getAttribute("role") || "",
      focused: el === active || (active && el.contains(active)),
      x: Math.round(r.left + r.width / 2),
      y: Math.round(r.top + r.height / 2)
    });
    if (items.length >= 70) break;
  }

  const hasInput = !!document.querySelector('input:not([type="hidden"]), textarea');
  const rawText = norm(document.body ? document.body.innerText : "").slice(0, 2200);
  return {
    title: document.title || "",
    url: location.href || "",
    focused,
    has_input: hasInput,
    item_count: items.length,
    items,
    visible_text: rawText
  };
})()`

// ReadScreen extracts live text, focused element, and visible clickable items from a webOS WebAppMgr page.
func (c *Client) ReadScreen(ctx context.Context, target *Target) (map[string]any, error) {
	callCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	sess, err := dial(callCtx, target.WebSocketDebuggerURL)
	if err != nil {
		return nil, fmt.Errorf("cdp dial %s: %w", target.Description, err)
	}
	defer sess.close()

	res, err := sess.evalJSON(callCtx, readScreenJS)
	if err != nil {
		return nil, err
	}
	res["app_id"] = target.Description
	res["available"] = true
	return res, nil
}

// ClickText finds a visible element matching text (case-insensitive substring), focuses it,
// and dispatches trusted CDP mouse press/release events at its center + DOM click.
func (c *Client) ClickText(ctx context.Context, target *Target, query string, matchIndex int) (map[string]any, error) {
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	sess, err := dial(callCtx, target.WebSocketDebuggerURL)
	if err != nil {
		return nil, fmt.Errorf("cdp dial %s: %w", target.Description, err)
	}
	defer sess.close()

	qJSON, _ := json.Marshal(strings.ToLower(strings.TrimSpace(query)))
	findJS := fmt.Sprintf(`(() => {
  const needle = %s;
  const pickIdx = %d;
  const vw = window.innerWidth || 1920;
  const vh = window.innerHeight || 1080;
  const norm = s => (s || "").replace(/\s+/g, " ").trim();
  const labelOf = el => norm(
    (el.getAttribute && (el.getAttribute("aria-label") || el.getAttribute("title") || el.getAttribute("alt"))) ||
    el.innerText || el.textContent || ""
  );

  const candidates = [];
  const all = Array.from(document.querySelectorAll('a, button, [role="button"], [role="link"], [role="menuitem"], [role="tab"], [tabindex], input, [data-a-target], div, span, p, h1, h2, h3, h4, li'));
  for (const el of all) {
    const r = el.getBoundingClientRect();
    if (r.width < 8 || r.height < 8 || r.bottom < 0 || r.top > vh + 100 || r.right < 0 || r.left > vw + 100) continue;
    const st = window.getComputedStyle(el);
    if (st.visibility === "hidden" || st.display === "none" || parseFloat(st.opacity) === 0) continue;
    const lbl = labelOf(el);
    if (!lbl || !lbl.toLowerCase().includes(needle)) continue;
    // Prefer tightest (smallest text length / interactive) match
    const isInteractive = /^(a|button|input)$/i.test(el.tagName) || el.hasAttribute("tabindex") || el.hasAttribute("role") || el.hasAttribute("data-a-target");
    candidates.push({ el, lbl: lbl.slice(0, 140), area: r.width * r.height, len: lbl.length, isInteractive, r });
  }
  if (candidates.length === 0) {
    return { found: false, matches: 0 };
  }
  candidates.sort((a, b) => {
    const aExact = a.lbl.toLowerCase() === needle ? 0 : 1;
    const bExact = b.lbl.toLowerCase() === needle ? 0 : 1;
    if (aExact !== bExact) return aExact - bExact;
    if (a.isInteractive !== b.isInteractive) return a.isInteractive ? -1 : 1;
    if (a.len !== b.len) return a.len - b.len;
    return a.area - b.area;
  });

  const idx = Math.max(0, Math.min(pickIdx, candidates.length - 1));
  const chosen = candidates[idx];
  const el = chosen.el;
  const clickable = el.closest('a, button, [role="button"], [role="link"], [tabindex], [data-a-target]') || el;
  clickable.scrollIntoView({ block: "center", inline: "center" });
  const r = clickable.getBoundingClientRect();
  if (!clickable.hasAttribute("tabindex") && !/^(a|button|input|select|textarea)$/i.test(clickable.tagName)) {
    clickable.setAttribute("tabindex", "-1");
  }
  const beforeSig = location.href + "|" + (document.body ? document.body.innerText.length + "|" + document.body.innerText.slice(0, 500) : "");
  try { clickable.focus(); } catch (e) {}
  const x = Math.round(r.left + r.width / 2);
  const y = Math.round(r.top + r.height / 2);
  return {
    found: true,
    matches: candidates.length,
    matched_text: chosen.lbl,
    tag: clickable.tagName.toLowerCase(),
    before_sig: beforeSig,
    x,
    y
  };
})()`, string(qJSON), matchIndex)

	info, err := sess.evalJSON(callCtx, findJS)
	if err != nil {
		return nil, err
	}
	found, _ := info["found"].(bool)
	if !found {
		return info, nil
	}

	beforeSig, _ := info["before_sig"].(string)
	delete(info, "before_sig")

	x, _ := info["x"].(float64)
	y, _ := info["y"].(float64)
	if x > 0 && y > 0 {
		// 1. Dispatch trusted Chromium hover + mouse click at the element's center.
		_, _ = sess.call(callCtx, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseMoved", "x": x, "y": y,
		})
		_, _ = sess.call(callCtx, "Input.dispatchMouseEvent", map[string]any{
			"type": "mousePressed", "x": x, "y": y, "button": "left", "clickCount": 1,
		})
		_, _ = sess.call(callCtx, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseReleased", "x": x, "y": y, "button": "left", "clickCount": 1,
		})
	}

	// 2. Wait briefly and check if the app reacted; if not (e.g. D-pad-only TV apps like Crunchyroll),
	// follow up with a trusted CDP Enter keypress on the focused/hovered element.
	select {
	case <-time.After(160 * time.Millisecond):
	case <-callCtx.Done():
	}

	afterCheck, err := sess.evalJSON(callCtx, `(() => ({ sig: location.href + "|" + (document.body ? document.body.innerText.length + "|" + document.body.innerText.slice(0, 500) : "") }))()`)
	afterSig, _ := afterCheck["sig"].(string)
	if err == nil && afterSig == beforeSig {
		_, _ = sess.call(callCtx, "Input.dispatchKeyEvent", map[string]any{
			"type":                  "keyDown",
			"key":                   "Enter",
			"code":                  "Enter",
			"windowsVirtualKeyCode": 13,
			"nativeVirtualKeyCode":  13,
		})
		_, _ = sess.call(callCtx, "Input.dispatchKeyEvent", map[string]any{
			"type":                  "keyUp",
			"key":                   "Enter",
			"code":                  "Enter",
			"windowsVirtualKeyCode": 13,
			"nativeVirtualKeyCode":  13,
		})
		info["enter_fallback"] = true
	}

	info["app_id"] = target.Description
	return info, nil
}

// TypeText types text into a webOS web app via CDP:
// 1) If a visible <input>/<textarea> exists, focuses it, sets/inserts text, and fires input events.
// 2) Otherwise (e.g. TV apps with custom on-screen React keyboards like Crunchyroll), tries clicking
//    matching single-character virtual keys or dispatching trusted CDP keyDown/char/keyUp events.
func (c *Client) TypeText(ctx context.Context, target *Target, text string, submit bool) (map[string]any, error) {
	callCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	sess, err := dial(callCtx, target.WebSocketDebuggerURL)
	if err != nil {
		return nil, fmt.Errorf("cdp dial %s: %w", target.Description, err)
	}
	defer sess.close()

	focusInputJS := `(() => {
  const inputs = Array.from(document.querySelectorAll('input:not([type="hidden"]), textarea'));
  let inp = inputs.find(e => e === document.activeElement);
  if (!inp) {
    inp = inputs.find(e => {
      const r = e.getBoundingClientRect();
      return r.width > 10 && r.height > 10;
    }) || inputs[0];
  }
  if (inp) {
    const r = inp.getBoundingClientRect();
    try { inp.focus(); } catch (e) {}
    return {
      mode: "input",
      x: Math.round(r.left + r.width / 2),
      y: Math.round(r.top + r.height / 2),
      had_value: Boolean(inp.value)
    };
  }
  return { mode: "keys" };
})()`

	res, err := sess.evalJSON(callCtx, focusInputJS)
	if err != nil {
		return nil, err
	}
	mode, _ := res["mode"].(string)

	if mode == "input" {
		x, _ := res["x"].(float64)
		y, _ := res["y"].(float64)
		if x > 0 && y > 0 {
			_, _ = sess.call(callCtx, "Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": x, "y": y})
			_, _ = sess.call(callCtx, "Input.dispatchMouseEvent", map[string]any{"type": "mousePressed", "x": x, "y": y, "button": "left", "clickCount": 1})
			_, _ = sess.call(callCtx, "Input.dispatchMouseEvent", map[string]any{"type": "mouseReleased", "x": x, "y": y, "button": "left", "clickCount": 1})
			time.Sleep(120 * time.Millisecond)
		}
		if hadVal, _ := res["had_value"].(bool); hadVal {
			_, _ = sess.evalJSON(callCtx, `(() => { const el = document.activeElement; if (el && el.select) el.select(); return { ok: true }; })()`)
			_, _ = sess.call(callCtx, "Input.dispatchKeyEvent", map[string]any{"type": "keyDown", "key": "Backspace", "code": "Backspace", "windowsVirtualKeyCode": 8})
			_, _ = sess.call(callCtx, "Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": "Backspace", "code": "Backspace", "windowsVirtualKeyCode": 8})
		}
		// Use trusted Chromium Input.insertText so React 18 controlled inputs (Crunchyroll, Twitch, etc.) always fire onChange.
		if _, ierr := sess.call(callCtx, "Input.insertText", map[string]any{"text": text}); ierr != nil {
			txtJSON, _ := json.Marshal(text)
			_, _ = sess.evalJSON(callCtx, fmt.Sprintf(`(() => {
  const inp = document.activeElement;
  if (!inp) return { ok: false };
  const proto = inp.tagName === "TEXTAREA" ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
  const desc = Object.getOwnPropertyDescriptor(proto, "value");
  if (desc && desc.set) desc.set.call(inp, %s); else inp.value = %s;
  inp.dispatchEvent(new Event("input", { bubbles: true }));
  inp.dispatchEvent(new Event("change", { bubbles: true }));
  return { ok: true };
})()`, string(txtJSON), string(txtJSON)))
		}
		res["value"] = text
	} else if mode == "keys" {
		// Try clicking on-screen virtual keyboard letters first (e.g. Crunchyroll/Twitch TV search keyboards).
		// Check if the page actually has single-letter keys (a, e, o) rendered.
		vkCheck, _ := sess.evalJSON(callCtx, `(() => {
  const norm = s => (s || "").trim().toLowerCase();
  const els = Array.from(document.querySelectorAll('button, [role="button"], [tabindex], div, span'));
  const map = {};
  for (const el of els) {
    const r = el.getBoundingClientRect();
    if (r.width < 12 || r.height < 12 || r.width > 220 || r.height > 160) continue;
    const t = norm(el.innerText || el.textContent || "");
    if (t.length === 1 && /^[a-z0-9]$/.test(t) && !map[t]) {
      map[t] = { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) };
    } else if ((t === "espaço" || t === "space" || t === "␣") && !map[" "]) {
      map[" "] = { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) };
    }
  }
  return { count: Object.keys(map).length, keys: map };
})()`)
		cnt, _ := vkCheck["count"].(float64)
		keysMap, _ := vkCheck["keys"].(map[string]any)
		if cnt >= 20 && keysMap != nil {
			typed := 0
			for _, ch := range strings.ToLower(text) {
				k := string(ch)
				pos, ok := keysMap[k].(map[string]any)
				if !ok {
					continue
				}
				x, _ := pos["x"].(float64)
				y, _ := pos["y"].(float64)
				if x > 0 && y > 0 {
					_, _ = sess.call(callCtx, "Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": x, "y": y})
					_, _ = sess.call(callCtx, "Input.dispatchMouseEvent", map[string]any{"type": "mousePressed", "x": x, "y": y, "button": "left", "clickCount": 1})
					_, _ = sess.call(callCtx, "Input.dispatchMouseEvent", map[string]any{"type": "mouseReleased", "x": x, "y": y, "button": "left", "clickCount": 1})
					typed++
					time.Sleep(45 * time.Millisecond)
				}
			}
			res["mode"] = "virtual_keyboard"
			res["typed_chars"] = typed
			return res, nil
		}

		// Fallback: dispatch trusted CDP keyboard events per character.
		for _, ch := range text {
			s := string(ch)
			_, _ = sess.call(callCtx, "Input.dispatchKeyEvent", map[string]any{"type": "keyDown", "text": s, "unmodifiedText": s, "key": s})
			_, _ = sess.call(callCtx, "Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": s})
			time.Sleep(25 * time.Millisecond)
		}
	}

	if submit {
		time.Sleep(120 * time.Millisecond)
		_, _ = sess.call(callCtx, "Input.dispatchKeyEvent", map[string]any{
			"type": "keyDown", "key": "Enter", "code": "Enter",
			"windowsVirtualKeyCode": 13, "nativeVirtualKeyCode": 13,
		})
		_, _ = sess.call(callCtx, "Input.dispatchKeyEvent", map[string]any{
			"type": "keyUp", "key": "Enter", "code": "Enter",
			"windowsVirtualKeyCode": 13, "nativeVirtualKeyCode": 13,
		})
	}
	return res, nil
}

// NavigateURL jumps directly to a URL or SPA hash route inside a webOS web app via CDP ($0, 0 LLM calls).
func (c *Client) NavigateURL(ctx context.Context, target *Target, targetURL string) error {
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	sess, err := dial(callCtx, target.WebSocketDebuggerURL)
	if err != nil {
		return fmt.Errorf("cdp dial %s: %w", target.Description, err)
	}
	defer sess.close()

	if strings.HasPrefix(targetURL, "#") {
		hJSON, _ := json.Marshal(targetURL)
		_, err = sess.evalJSON(callCtx, fmt.Sprintf(`(() => { window.location.hash = %s; return { ok: true, href: location.href }; })()`, string(hJSON)))
		return err
	}
	_, err = sess.call(callCtx, "Page.navigate", map[string]any{"url": targetURL})
	return err
}

// TrySelectFirstProfile detects a profile-selection screen ("Quem está assistindo?" / "Who's watching?")
// and immediately selects the first (leftmost) profile with 0 LLM calls.
func (c *Client) TrySelectFirstProfile(ctx context.Context, target *Target) (bool, string, error) {
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	sess, err := dial(callCtx, target.WebSocketDebuggerURL)
	if err != nil {
		return false, "", err
	}
	defer sess.close()

	res, err := sess.evalJSON(callCtx, `(() => {
  const bodyTxt = ((document.body && document.body.innerText) || "").toLowerCase();
  const isPicker =
    bodyTxt.includes("quem está assistindo") ||
    bodyTxt.includes("quem esta assistindo") ||
    bodyTxt.includes("who's watching") ||
    bodyTxt.includes("who is watching") ||
    bodyTxt.includes("escolha seu perfil") ||
    bodyTxt.includes("select profile");
  if (!isPicker) return { is_picker: false };

  const vw = window.innerWidth || 1920;
  const vh = window.innerHeight || 1080;
  const skip = /^(adicionar|add|sair|exit|gerenciar|manage|editar|edit|quem est|who|perfil|profile|voltar|back|\+)$/i;
  const norm = s => (s || "").replace(/\s+/g, " ").trim();

  const candidates = [];
  const els = Array.from(document.querySelectorAll('a, button, [role="button"], [tabindex], [data-t], [data-testid], div, li'));
  for (const el of els) {
    const r = el.getBoundingClientRect();
    if (r.width < 40 || r.height < 40 || r.width > 520 || r.height > 520) continue;
    if (r.top < vh * 0.15 || r.bottom > vh * 0.85 || r.left < 0 || r.right > vw) continue;
    const st = window.getComputedStyle(el);
    if (st.visibility === "hidden" || st.display === "none" || parseFloat(st.opacity) === 0) continue;
    const txt = norm(el.getAttribute("aria-label") || el.innerText || "");
    if (!txt || txt.length > 40 || skip.test(txt)) continue;
    if (/adicionar|sair|gerenciar|editar|quem est|who's/i.test(txt)) continue;
    candidates.push({ el, txt, x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2), left: r.left, area: r.width * r.height });
  }
  if (candidates.length === 0) {
    return { is_picker: true, fallback_enter: true };
  }
  // Pick the leftmost visible profile (first profile), breaking ties by tighter bounding box.
  candidates.sort((a, b) => {
    if (Math.abs(a.left - b.left) > 40) return a.left - b.left;
    return a.area - b.area;
  });
  const first = candidates[0];
  try { first.el.focus(); } catch (e) {}
  return { is_picker: true, name: first.txt, x: first.x, y: first.y };
})()`)
	if err != nil {
		return false, "", err
	}
	isPicker, _ := res["is_picker"].(bool)
	if !isPicker {
		return false, "", nil
	}
	name, _ := res["name"].(string)
	x, _ := res["x"].(float64)
	y, _ := res["y"].(float64)
	if x > 0 && y > 0 {
		_, _ = sess.call(callCtx, "Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": x, "y": y})
		_, _ = sess.call(callCtx, "Input.dispatchMouseEvent", map[string]any{"type": "mousePressed", "x": x, "y": y, "button": "left", "clickCount": 1})
		_, _ = sess.call(callCtx, "Input.dispatchMouseEvent", map[string]any{"type": "mouseReleased", "x": x, "y": y, "button": "left", "clickCount": 1})
		time.Sleep(120 * time.Millisecond)
	}
	// Always follow with trusted Enter for spatial-nav TV apps (Crunchyroll, Netflix, Disney+).
	_, _ = sess.call(callCtx, "Input.dispatchKeyEvent", map[string]any{
		"type": "keyDown", "key": "Enter", "code": "Enter",
		"windowsVirtualKeyCode": 13, "nativeVirtualKeyCode": 13,
	})
	_, _ = sess.call(callCtx, "Input.dispatchKeyEvent", map[string]any{
		"type": "keyUp", "key": "Enter", "code": "Enter",
		"windowsVirtualKeyCode": 13, "nativeVirtualKeyCode": 13,
	})
	return true, name, nil
}
