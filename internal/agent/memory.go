package agent

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	memoryTTL      = 60 * time.Second
	memoryMaxTurns = 4
)

type MemoryTurn struct {
	Timestamp time.Time
	UserHint  string
	Actions   []string
	Reply     string
	AppAfter  string
}

// Memory stores a lightweight 60-second sliding conversation history in RAM
// so voice/text follow-ups ("open the second one", "a bit louder", "go back") work naturally.
type Memory struct {
	mu    sync.Mutex
	turns []MemoryTurn
}

func NewMemory() *Memory {
	return &Memory{}
}

func (m *Memory) Clear() {
	m.mu.Lock()
	m.turns = nil
	m.mu.Unlock()
}

func (m *Memory) Add(t MemoryTurn) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if t.Timestamp.IsZero() {
		t.Timestamp = now
	}
	// If the previous turn expired (> 60s gap), start a fresh window.
	if len(m.turns) > 0 && now.Sub(m.turns[len(m.turns)-1].Timestamp) > memoryTTL {
		m.turns = nil
	}
	m.turns = append(m.turns, t)
	if len(m.turns) > memoryMaxTurns {
		m.turns = m.turns[len(m.turns)-memoryMaxTurns:]
	}
}

func (m *Memory) FormatForPrompt() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.turns) == 0 {
		return ""
	}
	now := time.Now()
	// Expire the whole session if inactive for > 60s.
	if now.Sub(m.turns[len(m.turns)-1].Timestamp) > memoryTTL {
		m.turns = nil
		return ""
	}
	var sb strings.Builder
	sb.WriteString("\nRecent conversation history (last 60s — use for follow-ups like 'louder', 'second one', 'go back', 'pause that').\n")
	sb.WriteString("IMPORTANT: If the user is repeating, correcting, or spelling a name/channel/title, IGNORE any previously misheard name from this history and use the new corrected name!\n")
	for i, t := range m.turns {
		age := int(now.Sub(t.Timestamp).Seconds())
		if age < 0 {
			age = 0
		}
		sb.WriteString(fmt.Sprintf("%d. (%ds ago)", i+1, age))
		if t.UserHint != "" && t.UserHint != "[voice command]" {
			sb.WriteString(fmt.Sprintf(" User: %q", t.UserHint))
		}
		if len(t.Actions) > 0 {
			sb.WriteString(" | Actions: [" + strings.Join(t.Actions, ", ") + "]")
		}
		if t.Reply != "" {
			sb.WriteString(fmt.Sprintf(" | Reply: %q", t.Reply))
		}
		if t.AppAfter != "" {
			sb.WriteString(" | App: " + t.AppAfter)
		}
		sb.WriteString("\n")
	}
	return sb.String()
}
