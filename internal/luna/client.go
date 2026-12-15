package luna

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const defaultTimeout = 6 * time.Second

// allowedURIs strictly limits which Luna service endpoints this daemon may call.
var allowedURIs = map[string]bool{
	"luna://com.webos.applicationManager/getForegroundAppInfo":     true,
	"luna://com.webos.applicationManager/listLaunchPoints":         true,
	"luna://com.webos.applicationManager/listApps":                 true,
	"luna://com.webos.service.applicationManager/launch":           true,
	"luna://com.webos.service.applicationManager/closeByAppId":     true,
	"luna://com.webos.audio/getVolume":                             true,
	"luna://com.webos.audio/setVolume":                             true,
	"luna://com.webos.audio/setMuted":                              true,
	"luna://com.webos.service.audio/setMute":                       true,
	"luna://com.webos.service.audio/setVolume":                     true,
	"luna://com.webos.service.eim/getAllInputStatus":               true,
	"luna://com.webos.service.tvpower/power/getPowerState":         true,
	"luna://com.webos.service.tvpower/power/turnOffScreen":         true,
	"luna://com.webos.service.tvpower/power/turnOnScreen":          true,
	"luna://com.webos.service.systemservice/powerOff":              true,
	"luna://com.webos.settingsservice/getSystemSettings":           true,
	"luna://com.webos.settingsservice/setSystemSettings":           true,
	"luna://com.webos.notification/createToast":                    true,
	"luna://com.webos.service.ime/insertText":                      true,
	"luna://com.webos.service.ime/sendEnterKey":                    true,
	"luna://com.webos.service.ime/deleteCharacters":                true,
	"luna://com.webos.service.networkinput/getPointerInputSocket":  true,
	"luna://com.webos.service.networkinput/sendSpecialKey":         true,
	"luna://com.webos.service.networkinput/test/sendKeyCode":       true,
	"luna://com.webos.service.networkinput/controls/play":          true,
	"luna://com.webos.service.networkinput/controls/pause":         true,
	"luna://com.webos.service.networkinput/controls/stop":          true,
	"luna://com.webos.service.networkinput/controls/rewind":        true,
	"luna://com.webos.service.networkinput/controls/fastForward":   true,
	"luna://com.webos.service.networkinput/controls/channelUp":     true,
	"luna://com.webos.service.networkinput/controls/channelDown":   true,
	"luna://com.webos.surfacemanager/captureCompositorOutput":      true,
	"luna://com.webos.service.capture/executeOneShot":              true,
	"luna://com.webos.service.voiceinput/getDevices":               true,
	"luna://com.webos.service.voiceinput/startStreaming":           true,
	"luna://com.webos.service.voiceinput/stopStreaming":            true,
}

type Client struct {
	Binary string
}

func New() *Client {
	return &Client{Binary: "luna-send"}
}

// Call executes an allowlisted Luna URI without invoking a shell and decodes the JSON response.
func (c *Client) Call(ctx context.Context, uri string, payload any) (map[string]any, error) {
	if !allowedURIs[uri] {
		return nil, fmt.Errorf("luna URI not allowed: %s", uri)
	}

	var rawPayload []byte
	if payload == nil {
		rawPayload = []byte("{}")
	} else {
		var err error
		rawPayload, err = json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("marshal payload: %w", err)
		}
	}

	callCtx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	cmd := exec.CommandContext(callCtx, c.Binary, "-n", "1", "-f", uri, string(rawPayload))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return nil, fmt.Errorf("luna-send %s failed: %w (%s)", uri, err, msg)
	}

	out := bytes.TrimSpace(stdout.Bytes())
	// luna-send occasionally prints multiple lines; decode the first complete JSON object.
	var resp map[string]any
	dec := json.NewDecoder(bytes.NewReader(out))
	if err := dec.Decode(&resp); err != nil {
		return nil, fmt.Errorf("decode luna response for %s: %w (raw: %s)", uri, err, string(out))
	}

	if ok, exists := resp["returnValue"].(bool); exists && !ok {
		errText, _ := resp["errorText"].(string)
		return resp, fmt.Errorf("luna error on %s: %s", uri, errText)
	}
	return resp, nil
}

// Convenience helpers

func (c *Client) GetForegroundApp(ctx context.Context) (map[string]any, error) {
	return c.Call(ctx, "luna://com.webos.applicationManager/getForegroundAppInfo", nil)
}

func (c *Client) ListLaunchPoints(ctx context.Context) (map[string]any, error) {
	return c.Call(ctx, "luna://com.webos.applicationManager/listLaunchPoints", nil)
}

func (c *Client) ListApps(ctx context.Context) (map[string]any, error) {
	return c.Call(ctx, "luna://com.webos.applicationManager/listApps", nil)
}

func (c *Client) LaunchApp(ctx context.Context, appID string, params map[string]any) (map[string]any, error) {
	body := map[string]any{"id": appID}
	if len(params) > 0 {
		body["params"] = params
	}
	return c.Call(ctx, "luna://com.webos.service.applicationManager/launch", body)
}

func (c *Client) LaunchKeepAlive(ctx context.Context, appID string) (map[string]any, error) {
	return c.Call(ctx, "luna://com.webos.service.applicationManager/launch", map[string]any{
		"id":        appID,
		"keepAlive": true,
	})
}

func (c *Client) CloseApp(ctx context.Context, appID string) (map[string]any, error) {
	return c.Call(ctx, "luna://com.webos.service.applicationManager/closeByAppId", map[string]any{"id": appID})
}

func (c *Client) GetVolume(ctx context.Context) (map[string]any, error) {
	return c.Call(ctx, "luna://com.webos.audio/getVolume", nil)
}

func (c *Client) SetVolume(ctx context.Context, volume int) (map[string]any, error) {
	if volume < 0 || volume > 100 {
		return nil, fmt.Errorf("volume must be between 0 and 100")
	}
	resp, err := c.Call(ctx, "luna://com.webos.audio/setVolume", map[string]any{"volume": volume})
	if err != nil {
		return c.Call(ctx, "luna://com.webos.service.audio/setVolume", map[string]any{"volume": volume})
	}
	return resp, nil
}

func (c *Client) SetMute(ctx context.Context, muted bool) (map[string]any, error) {
	resp, err := c.Call(ctx, "luna://com.webos.audio/setMuted", map[string]any{"muted": muted})
	if err != nil {
		return c.Call(ctx, "luna://com.webos.service.audio/setMute", map[string]any{"mute": muted})
	}
	return resp, nil
}

func (c *Client) GetInputs(ctx context.Context) (map[string]any, error) {
	return c.Call(ctx, "luna://com.webos.service.eim/getAllInputStatus", nil)
}

func (c *Client) GetPowerState(ctx context.Context) (map[string]any, error) {
	return c.Call(ctx, "luna://com.webos.service.tvpower/power/getPowerState", nil)
}

func (c *Client) TurnOffScreen(ctx context.Context) (map[string]any, error) {
	return c.Call(ctx, "luna://com.webos.service.tvpower/power/turnOffScreen", map[string]any{"standbyMode": "active"})
}

func (c *Client) TurnOnScreen(ctx context.Context) (map[string]any, error) {
	return c.Call(ctx, "luna://com.webos.service.tvpower/power/turnOnScreen", map[string]any{"standbyMode": "active"})
}

func (c *Client) PowerOff(ctx context.Context) (map[string]any, error) {
	return c.Call(ctx, "luna://com.webos.service.systemservice/powerOff", map[string]any{"reason": "remoteKey"})
}

func (c *Client) GetSettings(ctx context.Context, category string, keys []string) (map[string]any, error) {
	return c.Call(ctx, "luna://com.webos.settingsservice/getSystemSettings", map[string]any{
		"category": category,
		"keys":     keys,
	})
}

func (c *Client) SetSettings(ctx context.Context, category string, settings map[string]any) (map[string]any, error) {
	return c.Call(ctx, "luna://com.webos.settingsservice/setSystemSettings", map[string]any{
		"category": category,
		"settings": settings,
	})
}

func (c *Client) ShowToast(ctx context.Context, message string) (map[string]any, error) {
	if len(message) > 200 {
		message = message[:200]
	}
	return c.Call(ctx, "luna://com.webos.notification/createToast", map[string]any{
		"sourceId": "org.webosbrew.mcp",
		"message":  message,
	})
}

func (c *Client) InsertText(ctx context.Context, text string, replace bool) (map[string]any, error) {
	rep := 0
	if replace {
		rep = 1
	}
	return c.Call(ctx, "luna://com.webos.service.ime/insertText", map[string]any{
		"text":    text,
		"replace": rep,
	})
}

func (c *Client) SendEnterKey(ctx context.Context) (map[string]any, error) {
	return c.Call(ctx, "luna://com.webos.service.ime/sendEnterKey", nil)
}

func (c *Client) GetPointerInputSocket(ctx context.Context) (string, error) {
	resp, err := c.Call(ctx, "luna://com.webos.service.networkinput/getPointerInputSocket", nil)
	if err != nil {
		return "", err
	}
	sock, _ := resp["socketPath"].(string)
	if sock == "" {
		return "", fmt.Errorf("empty socketPath in response")
	}
	return sock, nil
}

func (c *Client) SendSpecialKey(ctx context.Context, key string) (map[string]any, error) {
	return c.Call(ctx, "luna://com.webos.service.networkinput/sendSpecialKey", map[string]any{"key": key})
}

func (c *Client) SendKeyCode(ctx context.Context, keyCode int) (map[string]any, error) {
	return c.Call(ctx, "luna://com.webos.service.networkinput/test/sendKeyCode", map[string]any{"keyCode": keyCode})
}

func (c *Client) VoiceStartStreaming(ctx context.Context, deviceType string) (string, error) {
	if deviceType == "" {
		deviceType = "remote"
	}
	resp, err := c.Call(ctx, "luna://com.webos.service.voiceinput/startStreaming", map[string]any{"deviceType": deviceType})
	if err != nil {
		return "", err
	}
	sock, _ := resp["socketPath"].(string)
	if sock == "" {
		return "", fmt.Errorf("voiceinput startStreaming returned empty socketPath")
	}
	return sock, nil
}

func (c *Client) VoiceStopStreaming(ctx context.Context, deviceType string) error {
	if deviceType == "" {
		deviceType = "remote"
	}
	_, err := c.Call(ctx, "luna://com.webos.service.voiceinput/stopStreaming", map[string]any{"deviceType": deviceType})
	return err
}
