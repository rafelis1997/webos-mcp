//go:build !linux

package voice

import (
	"context"

	"webos-mcp/internal/agent"
	"webos-mcp/internal/config"
	"webos-mcp/internal/luna"
)

type Status struct {
	Active      bool   `json:"active"`
	DevicePath  string `json:"device_path,omitempty"`
	Grabbed     bool   `json:"grabbed"`
	Recording   bool   `json:"recording"`
	LastCommand string `json:"last_command,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	LastTrigger string `json:"last_trigger,omitempty"`
}

type MagicWatcher struct {
	hub *UIHub
}

func NewMagicWatcher(_ *config.Store, _ *luna.Client, _ *agent.Runner, hub *UIHub, _ bool) *MagicWatcher {
	if hub == nil {
		hub = NewUIHub()
	}
	return &MagicWatcher{hub: hub}
}

func (m *MagicWatcher) UIHub() *UIHub                                      { return m.hub }
func (m *MagicWatcher) PreviewOverlay()                                    {}
func (m *MagicWatcher) DismissOverlay()                                    {}
func (m *MagicWatcher) BeginExternalOverlay(string) (uint64, bool)         { return 0, false }
func (m *MagicWatcher) UpdateExternalOverlay(uint64, string)               {}
func (m *MagicWatcher) FinishExternalOverlay(uint64, string, bool)         {}
func (m *MagicWatcher) Status() Status {
	return Status{}
}

func (m *MagicWatcher) Run(ctx context.Context) {
	<-ctx.Done()
}
