package websearch

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

type Client struct {
	http *http.Client

	mu       sync.Mutex
	geoCache *geoPoint
}

type geoPoint struct {
	City string
	Lat  float64
	Lon  float64
}

func New() *Client {
	return &Client{
		http: &http.Client{Timeout: 5 * time.Second},
	}
}

// Search queries free public APIs silently in the background (AwesomeAPI currency,
// Open-Meteo weather, Google News RSS PT-BR, Wikipedia PT-BR, DuckDuckGo Instant Answer).
func (c *Client) Search(ctx context.Context, query, kind, city string) map[string]any {
	query = strings.TrimSpace(query)
	kind = strings.ToLower(strings.TrimSpace(kind))
	city = strings.TrimSpace(city)
	qLow := strings.ToLower(query)

	if kind == "" || kind == "auto" {
		switch {
		case containsAny(qLow, "dólar", "dolar", "euro", "bitcoin", "btc", "cotação", "cotacao", "câmbio", "cambio"):
			kind = "currency"
		case containsAny(qLow, "tempo", "clima", "chuva", "chover", "chovendo", "temperatura", "previsão", "previsao", "graus", "weather"):
			kind = "weather"
		case containsAny(qLow, "streaming", "onde assistir", "onde tem", "qual streaming", "tem na netflix", "tem no prime", "tem na max", "tem na disney"):
			kind = "streaming"
		default:
			kind = "general"
		}
	}

	sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	out := map[string]any{
		"query": query,
		"kind":  kind,
	}

	switch kind {
	case "streaming":
		title := cleanStreamingQuery(query)
		if jw, err := c.fetchJustWatchBR(sctx, title); err == nil && len(jw) > 0 {
			out["streaming_br"] = jw
			return out
		}
		c.fetchGeneral(sctx, query, out)
		return out

	case "currency":
		if cur, err := c.fetchCurrency(sctx); err == nil {
			out["currency"] = cur
			return out
		}
		// Fallback to general search if currency API fails.
		c.fetchGeneral(sctx, query, out)
		return out

	case "weather":
		if w, err := c.fetchWeather(sctx, city, query); err == nil {
			out["weather"] = w
			return out
		}
		c.fetchGeneral(sctx, query, out)
		return out

	default:
		c.fetchGeneral(sctx, query, out)
		return out
	}
}

func (c *Client) fetchGeneral(ctx context.Context, query string, out map[string]any) {
	var wg sync.WaitGroup
	var mu sync.Mutex
	var bingItems []map[string]string
	var ddgItems []map[string]string

	wg.Add(4)
	go func() {
		defer wg.Done()
		if items, err := c.fetchBingRSS(ctx, query, 6); err == nil && len(items) > 0 {
			mu.Lock()
			bingItems = items
			mu.Unlock()
		}
	}()
	go func() {
		defer wg.Done()
		if items, err := c.fetchDDGLite(ctx, query, 5); err == nil && len(items) > 0 {
			mu.Lock()
			ddgItems = items
			mu.Unlock()
		}
	}()
	go func() {
		defer wg.Done()
		if items, err := c.fetchGoogleNewsRSS(ctx, query, 4); err == nil && len(items) > 0 {
			mu.Lock()
			out["news"] = items
			mu.Unlock()
		}
	}()
	go func() {
		defer wg.Done()
		if wiki, err := c.fetchWikipedia(ctx, query); err == nil && len(wiki) > 0 {
			mu.Lock()
			out["wikipedia"] = wiki
			mu.Unlock()
		}
	}()
	wg.Wait()

	// Merge organic web search results (Bing + DuckDuckGo Lite), deduplicated by normalized title.
	seen := map[string]bool{}
	merged := make([]map[string]string, 0, 8)
	addItems := func(items []map[string]string) {
		for _, it := range items {
			key := strings.ToLower(strings.TrimSpace(it["title"]))
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			merged = append(merged, it)
			if len(merged) >= 8 {
				return
			}
		}
	}
	addItems(bingItems)
	if len(merged) < 8 {
		addItems(ddgItems)
	}
	if len(merged) > 0 {
		out["web_results"] = merged
	}
}

func (c *Client) doGet(ctx context.Context, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "webos-mcp/1.0 (+https://github.com/webosbrew)")
	req.Header.Set("Accept-Language", "pt-BR,pt;q=0.9,en;q=0.7")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 512*1024))
}

// --- Currency (AwesomeAPI BR) ---

func (c *Client) fetchCurrency(ctx context.Context) (map[string]any, error) {
	body, err := c.doGet(ctx, "https://economia.awesomeapi.com.br/json/last/USD-BRL,EUR-BRL,BTC-BRL")
	if err != nil {
		return nil, err
	}
	var raw map[string]struct {
		Name       string `json:"name"`
		Bid        string `json:"bid"`
		High       string `json:"high"`
		Low        string `json:"low"`
		PctChange  string `json:"pctChange"`
		CreateDate string `json:"create_date"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	res := map[string]any{}
	for k, v := range raw {
		res[k] = map[string]any{
			"name":       v.Name,
			"bid_brl":    v.Bid,
			"high":       v.High,
			"low":        v.Low,
			"pct_change": v.PctChange + "%",
			"updated_at": v.CreateDate,
		}
	}
	return res, nil
}

// --- Weather (Open-Meteo + IP auto-location fallback) ---

func (c *Client) fetchWeather(ctx context.Context, city, query string) (map[string]any, error) {
	var pt *geoPoint
	if city != "" {
		if g, err := c.geocodeCity(ctx, city); err == nil {
			pt = g
		}
	}
	if pt == nil {
		if g, err := c.autoGeoIP(ctx); err == nil {
			pt = g
		}
	}
	if pt == nil {
		return nil, fmt.Errorf("could not determine location for weather")
	}

	u := fmt.Sprintf(
		"https://api.open-meteo.com/v1/forecast?latitude=%.4f&longitude=%.4f&current=temperature_2m,apparent_temperature,relative_humidity_2m,precipitation,weather_code,wind_speed_10m&daily=temperature_2m_max,temperature_2m_min,precipitation_probability_max,weather_code&timezone=auto&forecast_days=2",
		pt.Lat, pt.Lon,
	)
	body, err := c.doGet(ctx, u)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Current struct {
			Temp        float64 `json:"temperature_2m"`
			FeelsLike   float64 `json:"apparent_temperature"`
			Humidity    int     `json:"relative_humidity_2m"`
			PrecipMM    float64 `json:"precipitation"`
			WeatherCode int     `json:"weather_code"`
			WindKmh     float64 `json:"wind_speed_10m"`
		} `json:"current"`
		Daily struct {
			Time       []string  `json:"time"`
			MaxTemp    []float64 `json:"temperature_2m_max"`
			MinTemp    []float64 `json:"temperature_2m_min"`
			RainChance []int     `json:"precipitation_probability_max"`
			Code       []int     `json:"weather_code"`
		} `json:"daily"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}

	days := make([]map[string]any, 0, len(parsed.Daily.Time))
	for i := range parsed.Daily.Time {
		d := map[string]any{"date": parsed.Daily.Time[i]}
		if i < len(parsed.Daily.MinTemp) {
			d["min_c"] = parsed.Daily.MinTemp[i]
		}
		if i < len(parsed.Daily.MaxTemp) {
			d["max_c"] = parsed.Daily.MaxTemp[i]
		}
		if i < len(parsed.Daily.RainChance) {
			d["rain_probability_pct"] = parsed.Daily.RainChance[i]
		}
		if i < len(parsed.Daily.Code) {
			d["condition"] = wmoDescriptionPT(parsed.Daily.Code[i])
		}
		days = append(days, d)
	}

	return map[string]any{
		"city": pt.City,
		"now": map[string]any{
			"temp_c":       parsed.Current.Temp,
			"feels_like_c": parsed.Current.FeelsLike,
			"humidity_pct": parsed.Current.Humidity,
			"precip_mm":    parsed.Current.PrecipMM,
			"wind_kmh":     parsed.Current.WindKmh,
			"condition":    wmoDescriptionPT(parsed.Current.WeatherCode),
		},
		"forecast": days,
	}, nil
}

func (c *Client) geocodeCity(ctx context.Context, city string) (*geoPoint, error) {
	u := "https://geocoding-api.open-meteo.com/v1/search?name=" + url.QueryEscape(city) + "&count=1&language=pt&format=json"
	body, err := c.doGet(ctx, u)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Results []struct {
			Name   string  `json:"name"`
			Admin1 string  `json:"admin1"`
			Lat    float64 `json:"latitude"`
			Lon    float64 `json:"longitude"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &resp); err != nil || len(resp.Results) == 0 {
		return nil, fmt.Errorf("city not found")
	}
	r := resp.Results[0]
	label := r.Name
	if r.Admin1 != "" && !strings.EqualFold(r.Admin1, r.Name) {
		label = r.Name + ", " + r.Admin1
	}
	return &geoPoint{City: label, Lat: r.Lat, Lon: r.Lon}, nil
}

func (c *Client) autoGeoIP(ctx context.Context) (*geoPoint, error) {
	c.mu.Lock()
	if c.geoCache != nil {
		cp := *c.geoCache
		c.mu.Unlock()
		return &cp, nil
	}
	c.mu.Unlock()

	body, err := c.doGet(ctx, "https://ipwho.is/")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Success bool    `json:"success"`
		City    string  `json:"city"`
		Region  string  `json:"region"`
		Lat     float64 `json:"latitude"`
		Lon     float64 `json:"longitude"`
	}
	if err := json.Unmarshal(body, &resp); err != nil || !resp.Success {
		return nil, fmt.Errorf("geoip failed")
	}
	label := resp.City
	if resp.Region != "" && !strings.EqualFold(resp.Region, resp.City) {
		label = resp.City + ", " + resp.Region
	}
	pt := &geoPoint{City: label, Lat: resp.Lat, Lon: resp.Lon}
	c.mu.Lock()
	c.geoCache = pt
	c.mu.Unlock()
	return pt, nil
}

func wmoDescriptionPT(code int) string {
	switch {
	case code == 0:
		return "céu limpo"
	case code == 1 || code == 2:
		return "parcialmente nublado"
	case code == 3:
		return "nublado"
	case code == 45 || code == 48:
		return "neblina"
	case code >= 51 && code <= 57:
		return "garoa"
	case code >= 61 && code <= 67:
		return "chuva"
	case code >= 80 && code <= 82:
		return "pancadas de chuva"
	case code >= 95:
		return "tempestade com trovoadas"
	default:
		return fmt.Sprintf("código %d", code)
	}
}

// --- Bing Organic Search RSS (PT-BR) ---

type bingRSSDoc struct {
	Channel struct {
		Items []struct {
			Title       string `xml:"title"`
			Description string `xml:"description"`
			Link        string `xml:"link"`
		} `xml:"item"`
	} `xml:"channel"`
}

func (c *Client) fetchBingRSS(ctx context.Context, query string, maxItems int) ([]map[string]string, error) {
	u := "https://www.bing.com/search?q=" + url.QueryEscape(query) + "&format=rss&setlang=pt-br&mkt=pt-BR"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Accept-Language", "pt-BR,pt;q=0.9,en;q=0.7")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("bing rss HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return nil, err
	}
	var doc bingRSSDoc
	if err := xml.Unmarshal(body, &doc); err != nil {
		return nil, err
	}
	items := doc.Channel.Items
	if len(items) > maxItems {
		items = items[:maxItems]
	}
	out := make([]map[string]string, 0, len(items))
	for _, it := range items {
		title := cleanText(it.Title)
		snip := cleanText(it.Description)
		if title == "" && snip == "" {
			continue
		}
		out = append(out, map[string]string{
			"title":   title,
			"snippet": snip,
			"source":  "bing",
		})
	}
	return out, nil
}

// --- DuckDuckGo Lite Organic Web Search ---

var (
	ddgLinkRe    = regexp.MustCompile(`(?is)<a[^>]*class=['"]result-link['"][^>]*>(.*?)</a>`)
	ddgSnippetRe = regexp.MustCompile(`(?is)<td[^>]*class=['"]result-snippet['"][^>]*>(.*?)</td>`)
)

func (c *Client) fetchDDGLite(ctx context.Context, query string, maxItems int) ([]map[string]string, error) {
	u := "https://lite.duckduckgo.com/lite/?q=" + url.QueryEscape(query) + "&kl=br-pt"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Accept-Language", "pt-BR,pt;q=0.9,en;q=0.7")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("ddg lite HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return nil, err
	}
	page := string(body)
	links := ddgLinkRe.FindAllStringSubmatch(page, maxItems)
	snips := ddgSnippetRe.FindAllStringSubmatch(page, maxItems)
	out := make([]map[string]string, 0, len(links))
	for i, m := range links {
		title := cleanText(m[1])
		snip := ""
		if i < len(snips) {
			snip = cleanText(snips[i][1])
		}
		if title == "" {
			continue
		}
		out = append(out, map[string]string{
			"title":   title,
			"snippet": snip,
			"source":  "ddg",
		})
	}
	return out, nil
}

func cleanText(s string) string {
	s = htmlTagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

// --- Google News RSS (PT-BR) ---

type rssDoc struct {
	Channel struct {
		Items []struct {
			Title   string `xml:"title"`
			PubDate string `xml:"pubDate"`
			Source  string `xml:"source"`
		} `xml:"item"`
	} `xml:"channel"`
}

func (c *Client) fetchGoogleNewsRSS(ctx context.Context, query string, maxItems int) ([]map[string]string, error) {
	u := "https://news.google.com/rss/search?q=" + url.QueryEscape(query) + "&hl=pt-BR&gl=BR&ceid=BR:pt-419"
	body, err := c.doGet(ctx, u)
	if err != nil {
		return nil, err
	}
	var doc rssDoc
	if err := xml.Unmarshal(body, &doc); err != nil {
		return nil, err
	}
	items := doc.Channel.Items
	if len(items) > maxItems {
		items = items[:maxItems]
	}
	out := make([]map[string]string, 0, len(items))
	for _, it := range items {
		out = append(out, map[string]string{
			"title":  strings.TrimSpace(html.UnescapeString(it.Title)),
			"source": strings.TrimSpace(it.Source),
			"date":   strings.TrimSpace(it.PubDate),
		})
	}
	return out, nil
}

// --- Wikipedia PT-BR API ---

var htmlTagRe = regexp.MustCompile(`<[^>]+>`)

func (c *Client) fetchWikipedia(ctx context.Context, query string) ([]map[string]string, error) {
	u := "https://pt.wikipedia.org/w/api.php?action=query&list=search&srsearch=" + url.QueryEscape(query) + "&format=json&srlimit=3"
	body, err := c.doGet(ctx, u)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Query struct {
			Search []struct {
				Title   string `json:"title"`
				Snippet string `json:"snippet"`
			} `json:"search"`
		} `json:"query"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}
	out := make([]map[string]string, 0, len(parsed.Query.Search))
	for i, s := range parsed.Query.Search {
		snip := strings.TrimSpace(html.UnescapeString(htmlTagRe.ReplaceAllString(s.Snippet, "")))
		entry := map[string]string{
			"title":   s.Title,
			"snippet": snip,
		}
		// Fetch richer intro summary for the top hit.
		if i == 0 && s.Title != "" {
			if sum, serr := c.fetchWikiSummary(ctx, s.Title); serr == nil && sum != "" {
				entry["summary"] = sum
			}
		}
		out = append(out, entry)
	}
	return out, nil
}

func (c *Client) fetchWikiSummary(ctx context.Context, title string) (string, error) {
	slug := strings.ReplaceAll(strings.TrimSpace(title), " ", "_")
	u := "https://pt.wikipedia.org/api/rest_v1/page/summary/" + url.PathEscape(slug)
	body, err := c.doGet(ctx, u)
	if err != nil {
		return "", err
	}
	var resp struct {
		Extract string `json:"extract"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", err
	}
	ex := strings.TrimSpace(resp.Extract)
	if r := []rune(ex); len(r) > 420 {
		ex = string(r[:420]) + "..."
	}
	return ex, nil
}

// --- DuckDuckGo Instant Answer API ---

func (c *Client) fetchDDGInstant(ctx context.Context, query string) (map[string]any, error) {
	u := "https://api.duckduckgo.com/?q=" + url.QueryEscape(query) + "&format=json&no_html=1&skip_disambig=1"
	body, err := c.doGet(ctx, u)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Heading      string `json:"Heading"`
		AbstractText string `json:"AbstractText"`
		Answer       string `json:"Answer"`
		Related      []struct {
			Text string `json:"Text"`
		} `json:"RelatedTopics"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, err
	}
	out := map[string]any{}
	if resp.Heading != "" {
		out["heading"] = resp.Heading
	}
	if resp.Answer != "" {
		out["answer"] = resp.Answer
	}
	if resp.AbstractText != "" {
		out["abstract"] = resp.AbstractText
	}
	if len(resp.Related) > 0 {
		rel := make([]string, 0, 3)
		for i := 0; i < len(resp.Related) && len(rel) < 3; i++ {
			if t := strings.TrimSpace(resp.Related[i].Text); t != "" {
				rel = append(rel, t)
			}
		}
		if len(rel) > 0 {
			out["related"] = rel
		}
	}
	return out, nil
}

// --- JustWatch Brazil Streaming Availability (GraphQL) ---

var streamingNoiseRe = regexp.MustCompile(`(?i)\b(em qual|qual|onde|tem|assistir|ver|streaming|streamings|filme|série|serie|anime|no brasil|brasil|disponível|disponivel|está|esta|passa)\b`)

func cleanStreamingQuery(q string) string {
	cleaned := strings.TrimSpace(streamingNoiseRe.ReplaceAllString(q, " "))
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	cleaned = strings.Trim(cleaned, "?!.,:;\"'")
	if len(cleaned) >= 2 {
		return cleaned
	}
	return q
}

func (c *Client) fetchJustWatchBR(ctx context.Context, title string) ([]map[string]any, error) {
	const gql = `query GetSearchTitles($searchTitlesFilter: TitleFilter, $country: Country!, $language: Language!, $first: Int!) {
  popularTitles(country: $country, filter: $searchTitlesFilter, first: $first) {
    edges {
      node {
        objectType
        content(country: $country, language: $language) {
          title
          originalReleaseYear
          scoring { imdbScore }
        }
        offers(country: $country, platform: WEB) {
          monetizationType
          standardWebURL
          package { clearName }
        }
      }
    }
  }
}`
	payload := map[string]any{
		"operationName": "GetSearchTitles",
		"variables": map[string]any{
			"searchTitlesFilter": map[string]any{"searchQuery": title},
			"country":            "BR",
			"language":           "pt",
			"first":              3,
		},
		"query": gql,
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://apis.justwatch.com/graphql", bytes.NewReader(rawBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("justwatch HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return nil, err
	}

	var parsed struct {
		Data struct {
			PopularTitles struct {
				Edges []struct {
					Node struct {
						ObjectType string `json:"objectType"`
						Content    struct {
							Title   string `json:"title"`
							Year    int    `json:"originalReleaseYear"`
							Scoring struct {
								IMDBScore float64 `json:"imdbScore"`
							} `json:"scoring"`
						} `json:"content"`
						Offers []struct {
							MonetizationType string `json:"monetizationType"`
							StandardWebURL   string `json:"standardWebURL"`
							Package          struct {
								ClearName string `json:"clearName"`
							} `json:"package"`
						} `json:"offers"`
					} `json:"node"`
				} `json:"edges"`
			} `json:"popularTitles"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}

	results := make([]map[string]any, 0, len(parsed.Data.PopularTitles.Edges))
	for _, edge := range parsed.Data.PopularTitles.Edges {
		n := edge.Node
		if n.Content.Title == "" {
			continue
		}
		subSet := map[string]bool{}
		freeSet := map[string]bool{}
		rentSet := map[string]bool{}
		buySet := map[string]bool{}
		var sub, free, rent, buy []string
		links := map[string]string{}

		for _, off := range n.Offers {
			name := strings.TrimSpace(off.Package.ClearName)
			if name == "" {
				continue
			}
			// Collapse noisy "with Ads" suffix into main service if already seen
			baseName := strings.TrimSpace(strings.TrimSuffix(name, " with Ads"))
			switch off.MonetizationType {
			case "FLATRATE":
				if !subSet[baseName] {
					subSet[baseName] = true
					sub = append(sub, baseName)
					if off.StandardWebURL != "" {
						links[baseName] = off.StandardWebURL
					}
				}
			case "FREE", "ADS":
				if !freeSet[baseName] {
					freeSet[baseName] = true
					free = append(free, baseName)
				}
			case "RENT":
				if !rentSet[baseName] {
					rentSet[baseName] = true
					rent = append(rent, baseName)
				}
			case "BUY":
				if !buySet[baseName] {
					buySet[baseName] = true
					buy = append(buy, baseName)
				}
			}
		}

		entry := map[string]any{
			"title": n.Content.Title,
			"type":  n.ObjectType,
			"year":  n.Content.Year,
		}
		if n.Content.Scoring.IMDBScore > 0 {
			entry["imdb_score"] = n.Content.Scoring.IMDBScore
		}
		if len(sub) > 0 {
			entry["subscription_br"] = sub
		}
		if len(free) > 0 {
			entry["free_br"] = free
		}
		if len(rent) > 0 {
			entry["rent_br"] = rent
		}
		if len(buy) > 0 {
			entry["buy_br"] = buy
		}
		if len(links) > 0 {
			entry["links"] = links
		}
		results = append(results, entry)
	}
	return results, nil
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
