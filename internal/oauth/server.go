package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"webos-mcp/internal/config"
	"webos-mcp/internal/luna"
)

type authCode struct {
	Code          string
	ClientID      string
	ClientName    string
	RedirectURI   string
	CodeChallenge string
	Scope         string
	ExpiresAt     time.Time
}

type Server struct {
	store *config.Store
	luna  *luna.Client

	mu    sync.Mutex
	codes map[string]authCode
}

func New(store *config.Store, l *luna.Client) *Server {
	return &Server{
		store: store,
		luna:  l,
		codes: make(map[string]authCode),
	}
}

func (s *Server) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/.well-known/oauth-protected-resource", s.handleProtectedResourceMetadata)
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", s.handleProtectedResourceMetadata)
	mux.HandleFunc("/.well-known/oauth-authorization-server", s.handleAuthServerMetadata)
	mux.HandleFunc("/oauth/register", s.handleRegister)
	mux.HandleFunc("/oauth/authorize", s.handleAuthorize)
	mux.HandleFunc("/oauth/token", s.handleToken)
}

func (s *Server) BaseURL(r *http.Request) string {
	if pub := strings.TrimRight(s.store.PublicURL(), "/"); pub != "" {
		return pub
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if fwd := r.Header.Get("X-Forwarded-Proto"); fwd != "" {
		scheme = strings.Split(fwd, ",")[0]
		scheme = strings.TrimSpace(scheme)
	}
	host := r.Host
	if fwdHost := r.Header.Get("X-Forwarded-Host"); fwdHost != "" {
		host = strings.TrimSpace(strings.Split(fwdHost, ",")[0])
	}
	return fmt.Sprintf("%s://%s", scheme, host)
}

func (s *Server) ResourceMetadataHeader(r *http.Request) string {
	return fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource"`, s.BaseURL(r))
}

func (s *Server) handleProtectedResourceMetadata(w http.ResponseWriter, r *http.Request) {
	setCORS(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	base := s.BaseURL(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 base + "/mcp",
		"authorization_servers":    []string{base},
		"bearer_methods_supported": []string{"header"},
		"scopes_supported":         []string{"tv:control"},
	})
}

func (s *Server) handleAuthServerMetadata(w http.ResponseWriter, r *http.Request) {
	setCORS(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	base := s.BaseURL(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                base,
		"authorization_endpoint":                base + "/oauth/authorize",
		"token_endpoint":                        base + "/oauth/token",
		"registration_endpoint":                 base + "/oauth/register",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none"},
		"scopes_supported":                      []string{"tv:control"},
	})
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	setCORS(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_client_metadata"})
		return
	}
	if len(req.RedirectURIs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_redirect_uri"})
		return
	}
	for _, u := range req.RedirectURIs {
		parsed, err := url.Parse(u)
		if err != nil || (parsed.Scheme != "https" && parsed.Host != "localhost" && !strings.HasPrefix(parsed.Host, "127.0.0.1")) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_redirect_uri"})
			return
		}
	}

	client, err := s.store.RegisterOAuthClient(req.ClientName, req.RedirectURIs)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  client.ClientID,
		"client_name":                client.ClientName,
		"redirect_uris":              client.RedirectURIs,
		"token_endpoint_auth_method": "none",
		"grant_types":                []string{"authorization_code"},
		"response_types":             []string{"code"},
	})
}

func (s *Server) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		clientID := q.Get("client_id")
		redirectURI := q.Get("redirect_uri")
		state := q.Get("state")
		codeChallenge := q.Get("code_challenge")
		codeChallengeMethod := q.Get("code_challenge_method")
		scope := q.Get("scope")
		if scope == "" {
			scope = "tv:control"
		}

		client, ok := s.validateClientRedirect(clientID, redirectURI)
		if !ok {
			http.Error(w, "invalid client_id or redirect_uri", http.StatusBadRequest)
			return
		}
		if codeChallenge == "" || (codeChallengeMethod != "" && codeChallengeMethod != "S256") {
			http.Error(w, "PKCE S256 code_challenge is required", http.StatusBadRequest)
			return
		}

		// Generate (or reuse active) 6-digit PIN and flash it on the TV screen!
		pin, hasPin := s.store.CurrentPIN()
		if !hasPin {
			var err error
			pin, err = s.store.GeneratePIN(5 * time.Minute)
			if err != nil {
				http.Error(w, "failed to generate pairing PIN", http.StatusInternalServerError)
				return
			}
		}
		formattedPIN := pin.Code[:3] + "-" + pin.Code[3:]
		go func(name, code string) {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			_, _ = s.luna.ShowToast(ctx, fmt.Sprintf("MCP Pairing PIN (%s): %s", name, code))
		}(client.ClientName, formattedPIN)

		s.renderAuthorizePage(w, authPageData{
			ClientName:    client.ClientName,
			ClientID:      clientID,
			RedirectURI:   redirectURI,
			State:         state,
			CodeChallenge: codeChallenge,
			Scope:         scope,
		})

	case http.MethodPost:
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		clientID := r.FormValue("client_id")
		redirectURI := r.FormValue("redirect_uri")
		state := r.FormValue("state")
		codeChallenge := r.FormValue("code_challenge")
		scope := r.FormValue("scope")
		pinInput := r.FormValue("pin")

		client, ok := s.validateClientRedirect(clientID, redirectURI)
		if !ok {
			http.Error(w, "invalid client_id or redirect_uri", http.StatusBadRequest)
			return
		}

		if !s.store.ConsumePIN(pinInput) {
			s.renderAuthorizePage(w, authPageData{
				ClientName:    client.ClientName,
				ClientID:      clientID,
				RedirectURI:   redirectURI,
				State:         state,
				CodeChallenge: codeChallenge,
				Scope:         scope,
				Error:         "Invalid or expired PIN. Check your TV screen and try again.",
			})
			return
		}

		code, err := randomHex(24)
		if err != nil {
			http.Error(w, "failed to issue code", http.StatusInternalServerError)
			return
		}
		s.mu.Lock()
		s.codes[code] = authCode{
			Code:          code,
			ClientID:      clientID,
			ClientName:    client.ClientName,
			RedirectURI:   redirectURI,
			CodeChallenge: codeChallenge,
			Scope:         scope,
			ExpiresAt:     time.Now().Add(3 * time.Minute),
		}
		s.mu.Unlock()

		go func(name string) {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			_, _ = s.luna.ShowToast(ctx, fmt.Sprintf("MCP Paired: %s", name))
		}(client.ClientName)

		redir, _ := url.Parse(redirectURI)
		qv := redir.Query()
		qv.Set("code", code)
		if state != "" {
			qv.Set("state", state)
		}
		redir.RawQuery = qv.Encode()
		http.Redirect(w, r, redir.String(), http.StatusFound)

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleToken(w http.ResponseWriter, r *http.Request) {
	setCORS(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}

	grantType := r.FormValue("grant_type")
	code := r.FormValue("code")
	redirectURI := r.FormValue("redirect_uri")
	clientID := r.FormValue("client_id")
	codeVerifier := r.FormValue("code_verifier")

	if grantType != "authorization_code" || code == "" || codeVerifier == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}

	s.mu.Lock()
	entry, exists := s.codes[code]
	delete(s.codes, code)
	s.mu.Unlock()

	if !exists || time.Now().After(entry.ExpiresAt) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant", "error_description": "code expired or unknown"})
		return
	}
	if entry.ClientID != clientID || entry.RedirectURI != redirectURI {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant", "error_description": "client or redirect mismatch"})
		return
	}

	sum := sha256.Sum256([]byte(codeVerifier))
	computed := base64.RawURLEncoding.EncodeToString(sum[:])
	if subtle.ConstantTimeCompare([]byte(computed), []byte(entry.CodeChallenge)) != 1 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant", "error_description": "PKCE verification failed"})
		return
	}

	ttl := 365 * 24 * time.Hour
	tok, err := s.store.IssueOAuthToken(entry.ClientID, entry.ClientName, entry.Scope, ttl)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": tok.Token,
		"token_type":   "Bearer",
		"expires_in":   int(ttl.Seconds()),
		"scope":        tok.Scope,
	})
}

func (s *Server) validateClientRedirect(clientID, redirectURI string) (config.OAuthClient, bool) {
	if clientID == "" || redirectURI == "" {
		return config.OAuthClient{}, false
	}
	client, ok := s.store.GetOAuthClient(clientID)
	if !ok {
		return config.OAuthClient{}, false
	}
	for _, allowed := range client.RedirectURIs {
		if allowed == redirectURI {
			return client, true
		}
	}
	return config.OAuthClient{}, false
}

type authPageData struct {
	ClientName    string
	ClientID      string
	RedirectURI   string
	State         string
	CodeChallenge string
	Scope         string
	Error         string
}

var authTmpl = template.Must(template.New("auth").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Pair with LG webOS TV</title>
<style>
  body { font-family: -apple-system, BlinkMacSystemFont, sans-serif; background: #0b0e14; color: #f1f5f9; display: flex; align-items: center; justify-content: center; min-height: 100vh; margin: 0; padding: 16px; }
  .card { background: #151b26; border: 1px solid #263145; border-radius: 16px; padding: 28px; max-width: 380px; width: 100%; box-shadow: 0 20px 50px rgba(0,0,0,0.45); }
  h1 { font-size: 20px; margin: 0 0 8px; }
  p { color: #94a3b8; font-size: 14px; line-height: 1.5; margin: 0 0 20px; }
  strong { color: #e2e8f0; }
  input[type=text] { width: 100%; box-sizing: border-box; font-size: 28px; letter-spacing: 6px; text-align: center; padding: 14px; border-radius: 10px; border: 1px solid #334155; background: #0b0e14; color: #fff; margin-bottom: 16px; }
  button { width: 100%; padding: 14px; border-radius: 10px; border: none; background: #e11d48; color: #fff; font-size: 16px; font-weight: 600; cursor: pointer; }
  button:hover { background: #be123c; }
  .err { background: #3f1d27; border: 1px solid #9f1239; color: #fecdd3; padding: 10px 12px; border-radius: 8px; font-size: 13px; margin-bottom: 14px; }
</style>
</head>
<body>
  <div class="card">
    <h1>Pair LG webOS TV</h1>
    <p><strong>{{.ClientName}}</strong> is requesting MCP access to control your TV. Enter the 6-digit PIN shown on your TV screen.</p>
    {{if .Error}}<div class="err">{{.Error}}</div>{{end}}
    <form method="POST" action="/oauth/authorize">
      <input type="hidden" name="client_id" value="{{.ClientID}}">
      <input type="hidden" name="redirect_uri" value="{{.RedirectURI}}">
      <input type="hidden" name="state" value="{{.State}}">
      <input type="hidden" name="code_challenge" value="{{.CodeChallenge}}">
      <input type="hidden" name="scope" value="{{.Scope}}">
      <input type="text" name="pin" inputmode="numeric" autocomplete="one-time-code" placeholder="000-000" maxlength="7" required autofocus>
      <button type="submit">Authorize TV Control</button>
    </form>
  </div>
</body>
</html>`))

func (s *Server) renderAuthorizePage(w http.ResponseWriter, data authPageData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = authTmpl.Execute(w, data)
}

func setCORS(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
