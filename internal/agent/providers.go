package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

// --- Audio Transcription Fallback for Claude / OpenAI ---

func (r *Runner) transcribeAudio(ctx context.Context, audio []byte, mimeType string) (string, error) {
	// 1. Prefer OpenAI transcription when OpenAI key is configured.
	if oaiKey := strings.TrimSpace(r.store.OpenAIAPIKey()); oaiKey != "" {
		if txt, err := r.transcribeOpenAI(ctx, oaiKey, audio, mimeType); err == nil && strings.TrimSpace(txt) != "" {
			return strings.TrimSpace(txt), nil
		}
	}
	// 2. Fallback to Google Gemini Flash-Lite native audio transcription if a Google key is available.
	if gKey := strings.TrimSpace(r.store.GeminiFlashAPIKey()); gKey != "" {
		if txt, err := r.transcribeGemini(ctx, gKey, audio, mimeType); err == nil && strings.TrimSpace(txt) != "" {
			return strings.TrimSpace(txt), nil
		}
	}
	return "", fmt.Errorf("para comandos de voz no controle com Claude, configure também uma chave gratuita do Google Gemini ou da OpenAI (ou use comandos de texto no /remote)")
}

func (r *Runner) transcribeOpenAI(ctx context.Context, apiKey string, audio []byte, mimeType string) (string, error) {
	ext := "wav"
	if strings.Contains(mimeType, "webm") {
		ext = "webm"
	} else if strings.Contains(mimeType, "mp4") || strings.Contains(mimeType, "m4a") {
		ext = "m4a"
	} else if strings.Contains(mimeType, "ogg") {
		ext = "ogg"
	}

	models := []string{"gpt-4o-mini-transcribe", "whisper-1"}
	var lastErr error
	for _, mdl := range models {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		_ = mw.WriteField("model", mdl)
		fw, err := mw.CreateFormFile("file", "voice."+ext)
		if err != nil {
			return "", err
		}
		if _, err := fw.Write(audio); err != nil {
			return "", err
		}
		_ = mw.Close()

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.openai.com/v1/audio/transcriptions", &body)
		if err != nil {
			return "", err
		}
		req.Header.Set("Authorization", "Bearer "+apiKey)
		req.Header.Set("Content-Type", mw.FormDataContentType())

		resp, err := r.http.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
		_ = resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			lastErr = fmt.Errorf("openai transcribe HTTP %d: %s", resp.StatusCode, string(raw))
			continue
		}
		var out struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			lastErr = err
			continue
		}
		return strings.TrimSpace(out.Text), nil
	}
	return "", lastErr
}

func (r *Runner) transcribeGemini(ctx context.Context, apiKey string, audio []byte, mimeType string) (string, error) {
	endpoint := "https://generativelanguage.googleapis.com/v1beta/models/gemini-3.5-flash-lite:generateContent"
	reqBody := map[string]any{
		"contents": []map[string]any{
			{
				"role": "user",
				"parts": []map[string]any{
					{"text": "Transcribe the spoken TV command accurately in its original language (Portuguese or English). Output ONLY the transcribed text, nothing else."},
					{"inlineData": map[string]any{"mimeType": mimeType, "data": base64.StdEncoding.EncodeToString(audio)}},
				},
			},
		},
		"generationConfig": map[string]any{
			"temperature":    0.0,
			"thinkingConfig": map[string]any{"thinkingLevel": "MINIMAL"},
		},
	}
	raw, _ := json.Marshal(reqBody)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", apiKey)
	resp, err := r.http.Do(req)
	if err != nil {
		return "", err
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("gemini transcribe HTTP %d", resp.StatusCode)
	}
	var parsed geminiResponse
	if err := json.Unmarshal(body, &parsed); err != nil || len(parsed.Candidates) == 0 {
		return "", fmt.Errorf("empty gemini transcription")
	}
	var bits []string
	for _, rp := range parsed.Candidates[0].Content.Parts {
		var p geminiPart
		if json.Unmarshal(rp, &p) == nil && !p.Thought && strings.TrimSpace(p.Text) != "" {
			bits = append(bits, strings.TrimSpace(p.Text))
		}
	}
	return strings.TrimSpace(strings.Join(bits, " ")), nil
}

// --- JSON Schema conversion helper (Gemini UPPERCASE -> standard JSON Schema lowercase) ---

func toStandardJSONSchema(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if k == "type" {
				if s, ok := val.(string); ok {
					out[k] = strings.ToLower(s)
					continue
				}
			}
			out[k] = toStandardJSONSchema(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = toStandardJSONSchema(val)
		}
		return out
	default:
		return v
	}
}

func openAITools() []map[string]any {
	decls := toolDeclarations()
	out := make([]map[string]any, 0, len(decls))
	for _, d := range decls {
		out = append(out, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        d["name"],
				"description": d["description"],
				"parameters":  toStandardJSONSchema(d["parameters"]),
			},
		})
	}
	return out
}

func anthropicTools() []map[string]any {
	decls := toolDeclarations()
	out := make([]map[string]any, 0, len(decls))
	for _, d := range decls {
		out = append(out, map[string]any{
			"name":         d["name"],
			"description":  d["description"],
			"input_schema": toStandardJSONSchema(d["parameters"]),
		})
	}
	return out
}

// --- OpenAI Chat Completions Loop ---

func (r *Runner) runOpenAILoop(
	ctx context.Context,
	apiKey, model, sysPrompt, userText string,
	onProgress func(string),
	actions *[]ActionRecord,
) (string, error) {
	messages := []map[string]any{
		{"role": "system", "content": sysPrompt},
		{"role": "user", "content": userText},
	}
	tools := openAITools()

	var finalReply string
	const maxTurns = 4

	for turn := 0; turn < maxTurns; turn++ {
		reqBody := map[string]any{
			"model":       model,
			"messages":    messages,
			"tools":       tools,
			"tool_choice": "auto",
		}
		if !strings.HasPrefix(model, "o1") && !strings.HasPrefix(model, "o3") && !strings.HasPrefix(model, "gpt-5") {
			reqBody["temperature"] = 0.1
		}
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return "", err
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.openai.com/v1/chat/completions", bytes.NewReader(raw))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+apiKey)

		resp, err := r.http.Do(req)
		if err != nil {
			return "", fmt.Errorf("openai request: %w", err)
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
		_ = resp.Body.Close()
		if rerr != nil {
			return "", rerr
		}

		var parsed struct {
			Choices []struct {
				Message struct {
					Role      string `json:"role"`
					Content   string `json:"content"`
					ToolCalls []struct {
						ID       string `json:"id"`
						Type     string `json:"type"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"message"`
			} `json:"choices"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error,omitempty"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			return "", fmt.Errorf("openai decode HTTP %d: %w", resp.StatusCode, err)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			msg := string(body)
			if parsed.Error != nil && parsed.Error.Message != "" {
				msg = parsed.Error.Message
			}
			return "", fmt.Errorf("openai HTTP %d: %s", resp.StatusCode, msg)
		}
		if len(parsed.Choices) == 0 {
			break
		}

		msg := parsed.Choices[0].Message
		if len(msg.ToolCalls) == 0 {
			finalReply = strings.TrimSpace(msg.Content)
			break
		}

		// Record assistant message with tool_calls
		assistantMsg := map[string]any{
			"role":       "assistant",
			"tool_calls": msg.ToolCalls,
		}
		if msg.Content != "" {
			assistantMsg["content"] = msg.Content
		}
		messages = append(messages, assistantMsg)

		var attachedImages [][]byte
		for _, tc := range msg.ToolCalls {
			var args map[string]any
			_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
			if args == nil {
				args = map[string]any{}
			}
			if onProgress != nil {
				onProgress(friendlyToolLabel(tc.Function.Name, args))
			}
			t0 := time.Now()
			toolRes, imgBytes, sum, terr := r.execTool(ctx, tc.Function.Name, args)
			dur := time.Since(t0).Milliseconds()
			*actions = append(*actions, ActionRecord{
				Tool:       tc.Function.Name,
				Summary:    sum,
				OK:         terr == nil,
				DurationMs: dur,
			})
			var payload any
			if terr != nil {
				payload = map[string]any{"error": terr.Error()}
			} else {
				payload = toolRes
			}
			resBytes, _ := json.Marshal(payload)
			messages = append(messages, map[string]any{
				"role":         "tool",
				"tool_call_id": tc.ID,
				"content":      string(resBytes),
			})
			if len(imgBytes) > 0 {
				attachedImages = append(attachedImages, imgBytes)
			}
		}

		if len(attachedImages) > 0 {
			parts := []map[string]any{
				{"type": "text", "text": "Current TV screenshot from the tool above:"},
			}
			for _, img := range attachedImages {
				parts = append(parts, map[string]any{
					"type": "image_url",
					"image_url": map[string]any{
						"url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(img),
					},
				})
			}
			messages = append(messages, map[string]any{
				"role":    "user",
				"content": parts,
			})
		}
	}
	return finalReply, nil
}

// --- Anthropic Claude Messages API Loop ---

func (r *Runner) runAnthropicLoop(
	ctx context.Context,
	apiKey, model, sysPrompt, userText string,
	onProgress func(string),
	actions *[]ActionRecord,
) (string, error) {
	messages := []map[string]any{
		{"role": "user", "content": userText},
	}
	tools := anthropicTools()

	var finalReply string
	const maxTurns = 4

	for turn := 0; turn < maxTurns; turn++ {
		reqBody := map[string]any{
			"model":       model,
			"max_tokens":  600,
			"temperature": 0.1,
			"system":      sysPrompt,
			"tools":       tools,
			"messages":    messages,
		}
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return "", err
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.anthropic.com/v1/messages", bytes.NewReader(raw))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-api-key", apiKey)
		req.Header.Set("anthropic-version", "2023-06-01")

		resp, err := r.http.Do(req)
		if err != nil {
			return "", fmt.Errorf("anthropic request: %w", err)
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
		_ = resp.Body.Close()
		if rerr != nil {
			return "", rerr
		}

		var parsed struct {
			Content []struct {
				Type  string         `json:"type"`
				Text  string         `json:"text,omitempty"`
				ID    string         `json:"id,omitempty"`
				Name  string         `json:"name,omitempty"`
				Input map[string]any `json:"input,omitempty"`
			} `json:"content"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error,omitempty"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			return "", fmt.Errorf("anthropic decode HTTP %d: %w", resp.StatusCode, err)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			msg := string(body)
			if parsed.Error != nil && parsed.Error.Message != "" {
				msg = parsed.Error.Message
			}
			return "", fmt.Errorf("anthropic HTTP %d: %s", resp.StatusCode, msg)
		}

		type toolCall struct {
			ID    string
			Name  string
			Input map[string]any
		}
		var calls []toolCall
		var textBits []string
		assistantBlocks := make([]map[string]any, 0, len(parsed.Content))
		for _, blk := range parsed.Content {
			switch blk.Type {
			case "text":
				if strings.TrimSpace(blk.Text) != "" {
					textBits = append(textBits, strings.TrimSpace(blk.Text))
				}
				assistantBlocks = append(assistantBlocks, map[string]any{"type": "text", "text": blk.Text})
			case "tool_use":
				inp := blk.Input
				if inp == nil {
					inp = map[string]any{}
				}
				calls = append(calls, toolCall{ID: blk.ID, Name: blk.Name, Input: inp})
				assistantBlocks = append(assistantBlocks, map[string]any{
					"type":  "tool_use",
					"id":    blk.ID,
					"name":  blk.Name,
					"input": inp,
				})
			}
		}

		if len(calls) == 0 {
			finalReply = strings.Join(textBits, " ")
			break
		}

		messages = append(messages, map[string]any{
			"role":    "assistant",
			"content": assistantBlocks,
		})

		toolResultBlocks := make([]map[string]any, 0, len(calls))
		for _, tc := range calls {
			if onProgress != nil {
				onProgress(friendlyToolLabel(tc.Name, tc.Input))
			}
			t0 := time.Now()
			toolRes, imgBytes, sum, terr := r.execTool(ctx, tc.Name, tc.Input)
			dur := time.Since(t0).Milliseconds()
			*actions = append(*actions, ActionRecord{
				Tool:       tc.Name,
				Summary:    sum,
				OK:         terr == nil,
				DurationMs: dur,
			})
			var payload any
			if terr != nil {
				payload = map[string]any{"error": terr.Error()}
			} else {
				payload = toolRes
			}
			resBytes, _ := json.Marshal(payload)

			if len(imgBytes) > 0 {
				toolResultBlocks = append(toolResultBlocks, map[string]any{
					"type":        "tool_result",
					"tool_use_id": tc.ID,
					"content": []map[string]any{
						{"type": "text", "text": string(resBytes)},
						{
							"type": "image",
							"source": map[string]any{
								"type":       "base64",
								"media_type": "image/jpeg",
								"data":       base64.StdEncoding.EncodeToString(imgBytes),
							},
						},
					},
				})
			} else {
				toolResultBlocks = append(toolResultBlocks, map[string]any{
					"type":        "tool_result",
					"tool_use_id": tc.ID,
					"content":     string(resBytes),
				})
			}
		}

		messages = append(messages, map[string]any{
			"role":    "user",
			"content": toolResultBlocks,
		})
	}
	return finalReply, nil
}
