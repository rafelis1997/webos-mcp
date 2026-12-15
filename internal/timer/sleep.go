package timer

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"webos-mcp/internal/luna"
)

type Status struct {
	Active           bool   `json:"active"`
	Action           string `json:"action,omitempty"`
	FireAt           string `json:"fire_at,omitempty"`
	RemainingSeconds int    `json:"remaining_seconds,omitempty"`
}

// SleepManager runs an in-process timer that powers off the TV or turns off the screen.
type SleepManager struct {
	luna *luna.Client

	mu        sync.Mutex
	seq       uint64
	active    bool
	action    string
	fireAt    time.Time
	mainTimer *time.Timer
	warnTimer *time.Timer
}

func NewSleepManager(l *luna.Client) *SleepManager {
	return &SleepManager{luna: l}
}

// Set schedules a sleep timer for minutes (1..360) with action "power_off" or "screen_off".
func (m *SleepManager) Set(minutes int, action string) (Status, error) {
	if minutes < 1 || minutes > 360 {
		return Status{}, fmt.Errorf("minutes must be between 1 and 360")
	}
	if action == "" {
		action = "power_off"
	}
	if action != "power_off" && action != "screen_off" {
		return Status{}, fmt.Errorf("unknown sleep action %q (use power_off or screen_off)", action)
	}

	m.mu.Lock()
	m.stopLocked()
	m.seq++
	mySeq := m.seq
	dur := time.Duration(minutes) * time.Minute
	m.active = true
	m.action = action
	m.fireAt = time.Now().Add(dur)

	if minutes >= 2 {
		warnDelay := dur - time.Minute
		m.warnTimer = time.AfterFunc(warnDelay, func() {
			m.mu.Lock()
			stillValid := m.active && m.seq == mySeq
			act := m.action
			m.mu.Unlock()
			if !stillValid {
				return
			}
			msg := "Timer: desligando a TV em 1 minuto"
			if act == "screen_off" {
				msg = "Timer: apagando a tela em 1 minuto"
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, _ = m.luna.ShowToast(ctx, msg)
		})
	}

	m.mainTimer = time.AfterFunc(dur, func() {
		m.fire(mySeq)
	})
	st := m.statusLocked()
	m.mu.Unlock()

	log.Printf("sleep-timer: scheduled %s in %d min (fire_at=%s)", action, minutes, st.FireAt)
	return st, nil
}

func (m *SleepManager) fire(mySeq uint64) {
	m.mu.Lock()
	if !m.active || m.seq != mySeq {
		m.mu.Unlock()
		return
	}
	act := m.action
	m.stopLocked()
	m.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	log.Printf("sleep-timer: firing %s now", act)
	switch act {
	case "screen_off":
		if _, err := m.luna.TurnOffScreen(ctx); err != nil {
			log.Printf("sleep-timer: turnOffScreen failed: %v", err)
		}
	case "power_off":
		if _, err := m.luna.PowerOff(ctx); err != nil {
			log.Printf("sleep-timer: powerOff failed: %v", err)
		}
	}
}

// Cancel stops any active sleep timer.
func (m *SleepManager) Cancel() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	wasActive := m.active
	m.stopLocked()
	if wasActive {
		log.Printf("sleep-timer: cancelled")
	}
	return wasActive
}

func (m *SleepManager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.statusLocked()
}

func (m *SleepManager) stopLocked() {
	if m.mainTimer != nil {
		m.mainTimer.Stop()
		m.mainTimer = nil
	}
	if m.warnTimer != nil {
		m.warnTimer.Stop()
		m.warnTimer = nil
	}
	m.active = false
	m.action = ""
	m.fireAt = time.Time{}
}

func (m *SleepManager) statusLocked() Status {
	if !m.active {
		return Status{Active: false}
	}
	rem := int(time.Until(m.fireAt).Seconds())
	if rem < 0 {
		rem = 0
	}
	return Status{
		Active:           true,
		Action:           m.action,
		FireAt:           m.fireAt.Format(time.RFC3339),
		RemainingSeconds: rem,
	}
}
