package input

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"webos-mcp/internal/luna"
)

// AllowedButtons covers standard LG webOS remote buttons.
var AllowedButtons = map[string]bool{
	"UP": true, "DOWN": true, "LEFT": true, "RIGHT": true,
	"ENTER": true, "OK": true, "BACK": true, "EXIT": true, "HOME": true, "MENU": true,
	"VOLUMEUP": true, "VOLUMEDOWN": true, "MUTE": true,
	"CHANNELUP": true, "CHANNELDOWN": true,
	"PLAY": true, "PAUSE": true, "STOP": true, "REWIND": true, "FASTFORWARD": true,
	"INFO": true, "DASH": true, "ASTERISK": true, "CC": true, "GUIDE": true,
	"RED": true, "GREEN": true, "YELLOW": true, "BLUE": true,
	"0": true, "1": true, "2": true, "3": true, "4": true,
	"5": true, "6": true, "7": true, "8": true, "9": true,
}

// controlEndpoints maps media/channel buttons to dedicated networkinput/controls endpoints.
var controlEndpoints = map[string]string{
	"PLAY":        "luna://com.webos.service.networkinput/controls/play",
	"PAUSE":       "luna://com.webos.service.networkinput/controls/pause",
	"STOP":        "luna://com.webos.service.networkinput/controls/stop",
	"REWIND":      "luna://com.webos.service.networkinput/controls/rewind",
	"FASTFORWARD": "luna://com.webos.service.networkinput/controls/fastForward",
	"CHANNELUP":   "luna://com.webos.service.networkinput/controls/channelUp",
	"CHANNELDOWN": "luna://com.webos.service.networkinput/controls/channelDown",
}

// linuxKeyCodes provides Linux evdev keycodes (input-event-codes.h) as fallback via test/sendKeyCode.
var linuxKeyCodes = map[string]int{
	"UP": 103, "DOWN": 108, "LEFT": 105, "RIGHT": 106,
	"ENTER": 28, "BACK": 412, "EXIT": 174, "HOME": 172, "MENU": 139,
	"VOLUMEUP": 115, "VOLUMEDOWN": 114, "MUTE": 113,
	"PLAY": 207, "PAUSE": 119, "STOP": 128, "REWIND": 168, "FASTFORWARD": 208,
	"INFO": 358, "GUIDE": 362,
	"RED": 398, "GREEN": 399, "YELLOW": 400, "BLUE": 401,
	"0": 11, "1": 2, "2": 3, "3": 4, "4": 5, "5": 6, "6": 7, "7": 8, "8": 9, "9": 10,
}

type Pointer struct {
	mu   sync.Mutex
	luna *luna.Client
}

func NewPointer(l *luna.Client) *Pointer {
	return &Pointer{luna: l}
}

// PressButton injects a real uinput remote button event via com.webos.service.networkinput.
func (p *Pointer) PressButton(ctx context.Context, button string) error {
	btn := strings.ToUpper(strings.TrimSpace(button))
	if btn == "OK" || btn == "SELECT" {
		btn = "ENTER"
	}
	if btn == "FAST_FORWARD" || btn == "FF" {
		btn = "FASTFORWARD"
	}
	if !AllowedButtons[btn] {
		return fmt.Errorf("unsupported button %q", button)
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	// 1. Primary path: native Luna sendSpecialKey (verified on webOS 25 uinput)
	if _, err := p.luna.SendSpecialKey(ctx, btn); err == nil {
		return nil
	}

	// 2. Dedicated media/channel control endpoints
	if uri, ok := controlEndpoints[btn]; ok {
		if _, err := p.luna.Call(ctx, uri, nil); err == nil {
			return nil
		}
	}

	// 3. Fallback: raw Linux evdev keyCode via test/sendKeyCode
	if code, ok := linuxKeyCodes[btn]; ok {
		if _, err := p.luna.SendKeyCode(ctx, code); err == nil {
			return nil
		} else {
			return fmt.Errorf("press button %s failed: %w", btn, err)
		}
	}

	return fmt.Errorf("press button %s failed on webOS networkinput", btn)
}
