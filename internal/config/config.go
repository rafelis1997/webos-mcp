package config

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type OAuthClient struct {
	ClientID     string    `json:"client_id"`
	ClientName   string    `json:"client_name"`
	RedirectURIs []string  `json:"redirect_uris"`
	CreatedAt    time.Time `json:"created_at"`
}

type OAuthToken struct {
	Token      string    `json:"token"`
	ClientID   string    `json:"client_id"`
	ClientName string    `json:"client_name"`
	Scope      string    `json:"scope"`
	CreatedAt  time.Time `json:"created_at"`
	ExpiresAt  time.Time `json:"expires_at"`
}

type Data struct {
	StaticToken       string         `json:"static_token"`
	Paused            bool           `json:"paused"`
	ToastOnAction     bool           `json:"toast_on_action"`
	AllowPowerOff     bool           `json:"allow_power_off"`
	PublicURL         string         `json:"public_url,omitempty"`
	AIProvider        string         `json:"ai_provider,omitempty"`
	AIModel           string         `json:"ai_model,omitempty"`
	GeminiAPIKey      string         `json:"gemini_api_key,omitempty"`
	GeminiFlashAPIKey string         `json:"gemini_flash_api_key,omitempty"`
	AnthropicAPIKey   string         `json:"anthropic_api_key,omitempty"`
	OpenAIAPIKey      string         `json:"openai_api_key,omitempty"`
	TailscaleEnabled  *bool          `json:"tailscale_enabled,omitempty"`
	TailscaleHostname string         `json:"tailscale_hostname,omitempty"`
	VoiceGlossary     []string       `json:"voice_glossary,omitempty"`
	TermCounts        map[string]int `json:"term_counts,omitempty"`
	WoLMAC            string         `json:"wol_mac,omitempty"`
	WoLBroadcast      string         `json:"wol_broadcast,omitempty"`
	OAuthClients      []OAuthClient  `json:"oauth_clients,omitempty"`
	OAuthTokens       []OAuthToken   `json:"oauth_tokens,omitempty"`
}

type PairingPIN struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
}

type Store struct {
	mu   sync.RWMutex
	path string
	data Data
	pin  *PairingPIN
}

func Load(path string) (*Store, error) {
	s := &Store{
		path: path,
		data: Data{
			ToastOnAction: true,
			AllowPowerOff: false,
		},
	}

	raw, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(raw, &s.data); err != nil {
			return nil, fmt.Errorf("parse config %s: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}

	dirty := errors.Is(err, os.ErrNotExist)
	if s.data.StaticToken == "" {
		tok, err := randomHex(24)
		if err != nil {
			return nil, err
		}
		s.data.StaticToken = "wos_" + tok
		dirty = true
	}

	if dirty {
		if err := s.saveLocked(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) Snapshot() Data {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cp := s.data
	cp.OAuthClients = append([]OAuthClient(nil), s.data.OAuthClients...)
	cp.OAuthTokens = append([]OAuthToken(nil), s.data.OAuthTokens...)
	return cp
}

func (s *Store) ValidateBearer(token string) (clientLabel string, ok bool) {
	if token == "" {
		return "", false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	if subtle.ConstantTimeCompare([]byte(token), []byte(s.data.StaticToken)) == 1 {
		return "static-token", true
	}

	now := time.Now()
	for _, t := range s.data.OAuthTokens {
		if !t.ExpiresAt.IsZero() && now.After(t.ExpiresAt) {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(token), []byte(t.Token)) == 1 {
			if t.ClientName != "" {
				return t.ClientName, true
			}
			return t.ClientID, true
		}
	}
	return "", false
}

func (s *Store) IsPaused() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.Paused
}

func (s *Store) ToastOnAction() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.ToastOnAction
}

func (s *Store) AllowPowerOff() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.AllowPowerOff
}

func (s *Store) PublicURL() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.PublicURL
}

func (s *Store) GeminiAPIKey() string {
	s.mu.RLock()
	k := s.data.GeminiAPIKey
	s.mu.RUnlock()
	if k != "" {
		return k
	}
	return os.Getenv("GEMINI_API_KEY")
}

func (s *Store) SetGeminiAPIKey(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.GeminiAPIKey = key
	return s.saveLocked()
}

func (s *Store) GeminiFlashAPIKey() string {
	s.mu.RLock()
	k := s.data.GeminiFlashAPIKey
	fallback := s.data.GeminiAPIKey
	s.mu.RUnlock()
	if k != "" {
		return k
	}
	if env := os.Getenv("GEMINI_FLASH_API_KEY"); env != "" {
		return env
	}
	return fallback
}

func (s *Store) SetGeminiFlashAPIKey(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.GeminiFlashAPIKey = key
	return s.saveLocked()
}

func DefaultModelForProvider(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "anthropic", "claude":
		return "claude-haiku-4-5"
	case "openai", "gpt":
		return "gpt-4.1-mini"
	default:
		return "gemini-3.5-flash-lite"
	}
}

func NormalizeProvider(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "anthropic", "claude":
		return "anthropic"
	case "openai", "gpt":
		return "openai"
	default:
		return "google"
	}
}

func (s *Store) AIProvider() string {
	s.mu.RLock()
	p := s.data.AIProvider
	s.mu.RUnlock()
	return NormalizeProvider(p)
}

func (s *Store) AIModel() string {
	s.mu.RLock()
	p := NormalizeProvider(s.data.AIProvider)
	m := strings.TrimSpace(s.data.AIModel)
	s.mu.RUnlock()
	if m != "" {
		return m
	}
	return DefaultModelForProvider(p)
}

func (s *Store) AnthropicAPIKey() string {
	s.mu.RLock()
	k := s.data.AnthropicAPIKey
	s.mu.RUnlock()
	if k != "" {
		return k
	}
	return os.Getenv("ANTHROPIC_API_KEY")
}

func (s *Store) OpenAIAPIKey() string {
	s.mu.RLock()
	k := s.data.OpenAIAPIKey
	s.mu.RUnlock()
	if k != "" {
		return k
	}
	return os.Getenv("OPENAI_API_KEY")
}

func (s *Store) HasActiveAIKey() bool {
	switch s.AIProvider() {
	case "anthropic":
		return strings.TrimSpace(s.AnthropicAPIKey()) != ""
	case "openai":
		return strings.TrimSpace(s.OpenAIAPIKey()) != ""
	default:
		return strings.TrimSpace(s.GeminiFlashAPIKey()) != ""
	}
}

func (s *Store) SetAIConfig(provider, model, googleKey, anthropicKey, openaiKey *string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if provider != nil {
		newP := NormalizeProvider(*provider)
		if newP != NormalizeProvider(s.data.AIProvider) && model == nil {
			s.data.AIModel = DefaultModelForProvider(newP)
		}
		s.data.AIProvider = newP
	}
	if model != nil {
		s.data.AIModel = strings.TrimSpace(*model)
	}
	if googleKey != nil {
		s.data.GeminiFlashAPIKey = strings.TrimSpace(*googleKey)
	}
	if anthropicKey != nil {
		s.data.AnthropicAPIKey = strings.TrimSpace(*anthropicKey)
	}
	if openaiKey != nil {
		s.data.OpenAIAPIKey = strings.TrimSpace(*openaiKey)
	}
	return s.saveLocked()
}

func (s *Store) TailscaleConfig(defaultEnabled bool, defaultHostname string) (bool, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	en := defaultEnabled
	if s.data.TailscaleEnabled != nil {
		en = *s.data.TailscaleEnabled
	}
	host := strings.TrimSpace(s.data.TailscaleHostname)
	if host == "" {
		host = defaultHostname
	}
	if host == "" {
		host = "lg-tv"
	}
	return en, host
}

func (s *Store) SetTailscaleConfig(enabled *bool, hostname *string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if enabled != nil {
		v := *enabled
		s.data.TailscaleEnabled = &v
	}
	if hostname != nil {
		h := strings.TrimSpace(*hostname)
		if h != "" {
			s.data.TailscaleHostname = h
		}
	}
	return s.saveLocked()
}

func (s *Store) WoLConfig() (mac, broadcast string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.WoLMAC, s.data.WoLBroadcast
}

func (s *Store) SetWoLConfig(mac, broadcast *string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if mac != nil {
		s.data.WoLMAC = strings.TrimSpace(*mac)
	}
	if broadcast != nil {
		s.data.WoLBroadcast = strings.TrimSpace(*broadcast)
	}
	return s.saveLocked()
}

func (s *Store) VoiceGlossary() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string(nil), s.data.VoiceGlossary...)
}

func glossaryBase(entry string) string {
	if idx := strings.Index(entry, " ("); idx > 0 {
		return strings.TrimSpace(entry[:idx])
	}
	return strings.TrimSpace(entry)
}

// AddGlossaryTerm persists a custom or learned term (with optional pronunciation alias) into VoiceGlossary.
func (s *Store) AddGlossaryTerm(term, alias string) (string, error) {
	term = strings.TrimSpace(term)
	alias = strings.TrimSpace(alias)
	if len(term) < 2 || len(term) > 64 {
		return "", fmt.Errorf("term must be between 2 and 64 characters")
	}
	entry := term
	if alias != "" && !strings.EqualFold(alias, term) {
		entry = fmt.Sprintf("%s (sounds like %s)", term, alias)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for i, existing := range s.data.VoiceGlossary {
		if strings.EqualFold(glossaryBase(existing), term) {
			if alias != "" {
				s.data.VoiceGlossary[i] = entry
				return entry, s.saveLocked()
			}
			return existing, nil
		}
	}
	s.data.VoiceGlossary = append(s.data.VoiceGlossary, entry)
	if len(s.data.VoiceGlossary) > 60 {
		s.data.VoiceGlossary = s.data.VoiceGlossary[len(s.data.VoiceGlossary)-60:]
	}
	if err := s.saveLocked(); err != nil {
		return "", err
	}
	return entry, nil
}

// RemoveGlossaryTerm deletes a term from VoiceGlossary and clears its usage counter.
func (s *Store) RemoveGlossaryTerm(term string) (bool, error) {
	term = strings.TrimSpace(term)
	if term == "" {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := make([]string, 0, len(s.data.VoiceGlossary))
	removed := false
	for _, existing := range s.data.VoiceGlossary {
		if strings.EqualFold(glossaryBase(existing), term) || strings.EqualFold(existing, term) {
			removed = true
			continue
		}
		kept = append(kept, existing)
	}
	s.data.VoiceGlossary = kept
	if s.data.TermCounts != nil {
		delete(s.data.TermCounts, strings.ToLower(term))
	}
	if !removed {
		return false, nil
	}
	return true, s.saveLocked()
}

var glossaryStopWords = map[string]bool{
	"pesquisar": true, "search": true, "buscar": true, "início": true, "inicio": true,
	"home": true, "play": true, "pausar": true, "pause": true, "voltar": true, "back": true,
	"assistir": true, "continuar": true, "entrar": true, "sair": true, "exit": true,
	"configurações": true, "settings": true, "youtube": true, "twitch": true,
	"crunchyroll": true, "stremio": true, "netflix": true, "prime": true, "prime video": true,
	"disney": true, "disney+": true, "hbo max": true, "max": true, "ps5": true,
	"sim": true, "não": true, "nao": true, "ok": true, "cancelar": true, "fechar": true,
	"próximo": true, "proximo": true, "anterior": true, "ao vivo": true, "live": true,
	"seguir": true, "deixar de seguir": true, "episódios": true, "episodios": true,
}

// RecordSuccessfulTerm counts repeated successful channel/show queries and auto-promotes
// terms requested at least 2 times into the persistent VoiceGlossary.
func (s *Store) RecordSuccessfulTerm(term string) bool {
	term = strings.TrimSpace(term)
	if len(term) < 3 || len(term) > 42 {
		return false
	}
	low := strings.ToLower(term)
	if glossaryStopWords[low] {
		return false
	}
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.Contains(low, "ir para o perfil") {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.data.VoiceGlossary {
		if strings.EqualFold(glossaryBase(existing), term) {
			return false
		}
	}
	if s.data.TermCounts == nil {
		s.data.TermCounts = make(map[string]int)
	}
	if len(s.data.TermCounts) > 200 {
		// Prune single-use entries to keep config compact.
		for k, v := range s.data.TermCounts {
			if v <= 1 {
				delete(s.data.TermCounts, k)
			}
		}
	}
	s.data.TermCounts[low]++
	count := s.data.TermCounts[low]
	promoted := false
	if count >= 2 {
		s.data.VoiceGlossary = append(s.data.VoiceGlossary, term)
		if len(s.data.VoiceGlossary) > 60 {
			s.data.VoiceGlossary = s.data.VoiceGlossary[len(s.data.VoiceGlossary)-60:]
		}
		promoted = true
	}
	_ = s.saveLocked()
	return promoted
}

func (s *Store) UpdateSettings(paused, toastOnAction, allowPowerOff *bool, publicURL *string) (Data, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if paused != nil {
		s.data.Paused = *paused
	}
	if toastOnAction != nil {
		s.data.ToastOnAction = *toastOnAction
	}
	if allowPowerOff != nil {
		s.data.AllowPowerOff = *allowPowerOff
	}
	if publicURL != nil {
		s.data.PublicURL = *publicURL
	}
	if err := s.saveLocked(); err != nil {
		return Data{}, err
	}
	return s.data, nil
}

func (s *Store) RotateStaticToken() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tok, err := randomHex(24)
	if err != nil {
		return "", err
	}
	s.data.StaticToken = "wos_" + tok
	if err := s.saveLocked(); err != nil {
		return "", err
	}
	return s.data.StaticToken, nil
}

// GeneratePIN creates a fresh 6-digit pairing PIN valid for ttl.
func (s *Store) GeneratePIN(ttl time.Duration) (PairingPIN, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return PairingPIN{}, err
	}
	pin := PairingPIN{
		Code:      fmt.Sprintf("%06d", n.Int64()),
		ExpiresAt: time.Now().Add(ttl),
	}
	s.mu.Lock()
	s.pin = &pin
	s.mu.Unlock()
	return pin, nil
}

// CurrentPIN returns the active pairing PIN if not expired.
func (s *Store) CurrentPIN() (PairingPIN, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.pin == nil || time.Now().After(s.pin.ExpiresAt) {
		return PairingPIN{}, false
	}
	return *s.pin, true
}

// ConsumePIN verifies a 6-digit PIN (stripping spaces/dashes) and invalidates it on match.
func (s *Store) ConsumePIN(input string) bool {
	cleaned := make([]byte, 0, len(input))
	for i := 0; i < len(input); i++ {
		c := input[i]
		if c >= '0' && c <= '9' {
			cleaned = append(cleaned, c)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pin == nil || time.Now().After(s.pin.ExpiresAt) {
		return false
	}
	if subtle.ConstantTimeCompare(cleaned, []byte(s.pin.Code)) != 1 {
		return false
	}
	s.pin = nil
	return true
}

func (s *Store) RegisterOAuthClient(name string, redirectURIs []string) (OAuthClient, error) {
	id, err := randomHex(12)
	if err != nil {
		return OAuthClient{}, err
	}
	if name == "" {
		name = "MCP Client"
	}
	client := OAuthClient{
		ClientID:     "tvclient_" + id,
		ClientName:   name,
		RedirectURIs: redirectURIs,
		CreatedAt:    time.Now().UTC(),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.OAuthClients = append(s.data.OAuthClients, client)
	// Keep at most 50 clients
	if len(s.data.OAuthClients) > 50 {
		s.data.OAuthClients = s.data.OAuthClients[len(s.data.OAuthClients)-50:]
	}
	if err := s.saveLocked(); err != nil {
		return OAuthClient{}, err
	}
	return client, nil
}

func (s *Store) GetOAuthClient(clientID string) (OAuthClient, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, c := range s.data.OAuthClients {
		if c.ClientID == clientID {
			return c, true
		}
	}
	return OAuthClient{}, false
}

func (s *Store) IssueOAuthToken(clientID, clientName, scope string, ttl time.Duration) (OAuthToken, error) {
	raw, err := randomHex(32)
	if err != nil {
		return OAuthToken{}, err
	}
	now := time.Now().UTC()
	tok := OAuthToken{
		Token:      "woso_" + raw,
		ClientID:   clientID,
		ClientName: clientName,
		Scope:      scope,
		CreatedAt:  now,
		ExpiresAt:  now.Add(ttl),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Prune expired tokens
	kept := s.data.OAuthTokens[:0]
	for _, existing := range s.data.OAuthTokens {
		if existing.ExpiresAt.IsZero() || existing.ExpiresAt.After(now) {
			kept = append(kept, existing)
		}
	}
	s.data.OAuthTokens = append(kept, tok)
	if err := s.saveLocked(); err != nil {
		return OAuthToken{}, err
	}
	return tok, nil
}

func (s *Store) RevokeOAuthToken(prefixOrClientID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := make([]OAuthToken, 0, len(s.data.OAuthTokens))
	for _, t := range s.data.OAuthTokens {
		if t.ClientID == prefixOrClientID || t.Token == prefixOrClientID {
			continue
		}
		kept = append(kept, t)
	}
	s.data.OAuthTokens = kept
	return s.saveLocked()
}

func (s *Store) saveLocked() error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}
	raw, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("write config temp: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename config: %w", err)
	}
	return nil
}

func randomHex(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
