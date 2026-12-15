//go:build linux

package voice

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"log"
	"math"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"webos-mcp/internal/agent"
	"webos-mcp/internal/config"
	"webos-mcp/internal/luna"
)

const (
	targetDeviceName = "LGE M-RCU - Builtin [0]"
	proxyDeviceName  = "LGE M-RCU - MCP"
	overlayAppID     = "amazon.alexapr"
	alexaKeyCode     = 1086

	evSyn = 0x00
	evKey = 0x01
	evRel = 0x02
	evAbs = 0x03

	// Linux ioctl constants
	iocWrite = 1
	iocRead  = 2

	uiDevCreate  = 0x00005501
	uiDevDestroy = 0x00005502
	uiSetEvBit   = 0x40045564
	uiSetKeyBit  = 0x40045565
	uiSetRelBit  = 0x40045566
	uiSetAbsBit  = 0x40045567

	eviocGrab = 0x40044590
)

func ioc(dir, typ, nr, size uintptr) uintptr {
	return (dir << 30) | (size << 16) | (typ << 8) | nr
}

func eviocGName(length uintptr) uintptr {
	return ioc(iocRead, 'E', 0x06, length)
}

func eviocGID() uintptr {
	return ioc(iocRead, 'E', 0x02, 8)
}

func eviocGBit(ev, length uintptr) uintptr {
	return ioc(iocRead, 'E', 0x20+ev, length)
}

func eviocGAbs(abs uintptr) uintptr {
	return ioc(iocRead, 'E', 0x40+abs, 24)
}

type inputID struct {
	BusType uint16
	Vendor  uint16
	Product uint16
	Version uint16
}

type inputAbsInfo struct {
	Value      int32
	Minimum    int32
	Maximum    int32
	Fuzz       int32
	Flat       int32
	Resolution int32
}

// uinputUserDev matches Linux struct uinput_user_dev (1116 bytes, identical on 32/64-bit).
type uinputUserDev struct {
	Name      [80]byte
	ID        inputID
	FFEffects uint32
	AbsMax    [64]int32
	AbsMin    [64]int32
	AbsFuzz   [64]int32
	AbsFlat   [64]int32
}

type Status struct {
	Active       bool   `json:"active"`
	DevicePath   string `json:"device_path,omitempty"`
	Grabbed      bool   `json:"grabbed"`
	Recording    bool   `json:"recording"`
	LastCommand  string `json:"last_command,omitempty"`
	LastError    string `json:"last_error,omitempty"`
	LastTrigger  string `json:"last_trigger,omitempty"`
}

type MagicWatcher struct {
	store *config.Store
	luna  *luna.Client
	agent *agent.Runner
	hub   *UIHub
	grab  bool

	mu          sync.Mutex
	active      bool
	devicePath  string
	grabbed     bool
	recording   bool
	cancelRun   context.CancelFunc
	pressedAt   time.Time
	stopCh      chan struct{}
	sessionSeq  uint64
	lastCommand string
	lastError   string
	lastTrigger time.Time
}

func NewMagicWatcher(store *config.Store, l *luna.Client, ag *agent.Runner, hub *UIHub, grab bool) *MagicWatcher {
	if hub == nil {
		hub = NewUIHub()
	}
	return &MagicWatcher{
		store: store,
		luna:  l,
		agent: ag,
		hub:   hub,
		grab:  grab,
	}
}

func (m *MagicWatcher) UIHub() *UIHub {
	return m.hub
}

func (m *MagicWatcher) showOverlay(ev UIEvent) bool {
	m.hub.Publish(ev)
	if m.hub.SubscriberCount() > 0 {
		// Overlay Chromium process is already warm & connected over SSE:
		// fire LaunchKeepAlive asynchronously to bring the hidden overlay window to front instantaneously.
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_, _ = m.luna.LaunchKeepAlive(ctx, overlayAppID)
		}()
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := m.luna.LaunchKeepAlive(ctx, overlayAppID)
	return err == nil
}

func (m *MagicWatcher) prewarmOverlay(ctx context.Context) {
	go func() {
		// Initial wait so surface-manager is ready after cold boot/restart.
		select {
		case <-time.After(3 * time.Second):
		case <-ctx.Done():
			return
		}
		tryWarm := func() {
			if m.hub.SubscriberCount() > 0 {
				return
			}
			wctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			if _, err := m.luna.LaunchKeepAlive(wctx, overlayAppID); err == nil {
				log.Printf("magic-voice: prewarmed %s in background", overlayAppID)
			}
		}
		tryWarm()
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				tryWarm()
			}
		}
	}()
}

func (m *MagicWatcher) scheduleCloseOverlay(mySeq uint64, delay time.Duration) {
	go func() {
		time.Sleep(delay)
		m.mu.Lock()
		stillSame := m.sessionSeq == mySeq && !m.recording
		m.mu.Unlock()
		if !stillSame {
			return
		}
		// Keep Chromium warm in RAM: publish "idle" so index.html fades out and calls webOSSystem.hide().
		m.hub.Publish(UIEvent{State: "idle"})
	}()
}

// PreviewOverlay triggers a short live demo of the Alexa-style voice overlay on the TV.
func (m *MagicWatcher) PreviewOverlay() {
	m.mu.Lock()
	m.sessionSeq++
	seq := m.sessionSeq
	m.mu.Unlock()

	go func() {
		m.showOverlay(UIEvent{State: "listening", Label: "Ouvindo...", Level: 0.2})
		levels := []float64{0.3, 0.72, 0.95, 0.55, 0.85, 0.42, 0.68, 0.25}
		for _, lv := range levels {
			time.Sleep(180 * time.Millisecond)
			m.hub.Publish(UIEvent{State: "listening", Label: "Ouvindo...", Level: lv})
		}
		m.hub.Publish(UIEvent{State: "processing", Label: "Pensando..."})
		time.Sleep(1100 * time.Millisecond)
		m.hub.Publish(UIEvent{State: "done", Label: "Assistente pronto no botão da Alexa!"})
		m.scheduleCloseOverlay(seq, 2500*time.Millisecond)
	}()
}

// BeginExternalOverlay opens the glowing bottom overlay for external triggers (/ask, /remote, Shortcuts, Watch).
func (m *MagicWatcher) BeginExternalOverlay(label string) (uint64, bool) {
	m.mu.Lock()
	if m.recording {
		m.mu.Unlock()
		return 0, false
	}
	m.sessionSeq++
	seq := m.sessionSeq
	m.mu.Unlock()

	if label == "" {
		label = "Pensando..."
	}
	ok := m.showOverlay(UIEvent{State: "processing", Label: label})
	return seq, ok
}

func (m *MagicWatcher) UpdateExternalOverlay(seq uint64, label string) {
	if seq == 0 {
		return
	}
	m.mu.Lock()
	same := m.sessionSeq == seq && !m.recording
	m.mu.Unlock()
	if !same {
		return
	}
	m.hub.Publish(UIEvent{State: "processing", Label: label})
}

func useSideCard(text string) bool {
	cleaned := strings.TrimSpace(text)
	return len([]rune(cleaned)) > 135 || strings.Contains(cleaned, "\n")
}

func doneOverlayDelay(text string) time.Duration {
	if useSideCard(text) {
		// Side card is user-dismissible via Back or clicking outside; keep a generous 60s safety auto-close.
		return 60 * time.Second
	}
	n := len([]rune(strings.TrimSpace(text)))
	if n > 56 {
		return 5200 * time.Millisecond
	}
	return 2800 * time.Millisecond
}

// DismissOverlay immediately closes the active overlay/side-card (called when user presses Back or clicks outside).
func (m *MagicWatcher) DismissOverlay() {
	m.mu.Lock()
	if m.recording {
		m.mu.Unlock()
		return
	}
	if m.cancelRun != nil {
		m.cancelRun()
		m.cancelRun = nil
	}
	m.sessionSeq++
	m.mu.Unlock()
	m.hub.Publish(UIEvent{State: "idle"})
}

func (m *MagicWatcher) FinishExternalOverlay(seq uint64, text string, isErr bool) {
	if seq == 0 {
		return
	}
	m.mu.Lock()
	same := m.sessionSeq == seq && !m.recording
	m.mu.Unlock()
	if !same {
		return
	}
	state := "done"
	layout := "pill"
	delay := doneOverlayDelay(text)
	maxChars := 280
	if isErr {
		state = "error"
		delay = 3400 * time.Millisecond
	} else if useSideCard(text) {
		layout = "sidecard"
		maxChars = 900
	}
	m.hub.Publish(UIEvent{State: state, Layout: layout, Label: truncate(text, maxChars)})
	m.scheduleCloseOverlay(seq, delay)
}

func (m *MagicWatcher) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	lt := ""
	if !m.lastTrigger.IsZero() {
		lt = m.lastTrigger.Format(time.RFC3339)
	}
	return Status{
		Active:      m.active,
		DevicePath:  m.devicePath,
		Grabbed:     m.grabbed,
		Recording:   m.recording,
		LastCommand: m.lastCommand,
		LastError:   m.lastError,
		LastTrigger: lt,
	}
}

func (m *MagicWatcher) Run(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		err := m.runOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("magic-voice: watcher stopped (%v), retrying in 5s", err)
			m.setLastError(err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func (m *MagicWatcher) setLastError(msg string) {
	m.mu.Lock()
	m.lastError = msg
	m.mu.Unlock()
}

func findMagicRemoteDevice() (string, error) {
	for i := 0; i < 20; i++ {
		path := fmt.Sprintf("/dev/input/event%d", i)
		fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
		if err != nil {
			continue
		}
		var nameBuf [256]byte
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), eviocGName(uintptr(len(nameBuf))), uintptr(unsafe.Pointer(&nameBuf[0])))
		_ = syscall.Close(fd)
		if errno != 0 {
			continue
		}
		name := cString(nameBuf[:])
		if name == targetDeviceName {
			return path, nil
		}
	}
	return "", fmt.Errorf("device %q not found in /dev/input/event*", targetDeviceName)
}

func cString(b []byte) string {
	if idx := bytes.IndexByte(b, 0); idx >= 0 {
		return string(b[:idx])
	}
	return string(b)
}

func bitSet(mask []byte, bit int) bool {
	idx := bit / 8
	if idx < 0 || idx >= len(mask) {
		return false
	}
	return (mask[idx] & (1 << uint(bit%8))) != 0
}

func createCloneUinput(srcFd int) (int, error) {
	ufd, err := syscall.Open("/dev/uinput", syscall.O_WRONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("open /dev/uinput: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, uintptr(ufd), uiDevDestroy, 0)
			_ = syscall.Close(ufd)
		}
	}()

	var id inputID
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(srcFd), eviocGID(), uintptr(unsafe.Pointer(&id))); errno != 0 {
		id = inputID{BusType: 0x0003, Vendor: 0, Product: 0, Version: 4}
	}

	var evBits [4]byte
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(srcFd), eviocGBit(0, uintptr(len(evBits))), uintptr(unsafe.Pointer(&evBits[0]))); errno != 0 {
		return -1, fmt.Errorf("EVIOCGBIT(0): %v", errno)
	}

	var udev uinputUserDev
	copy(udev.Name[:], proxyDeviceName)
	udev.ID = id

	// Enable EV types and clone bits for KEY, REL, ABS.
	for ev := 1; ev < 32; ev++ {
		if !bitSet(evBits[:], ev) {
			continue
		}
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(ufd), uiSetEvBit, uintptr(ev)); errno != 0 {
			continue
		}
		switch ev {
		case evKey:
			var keyBits [256]byte
			n, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(srcFd), eviocGBit(evKey, uintptr(len(keyBits))), uintptr(unsafe.Pointer(&keyBits[0])))
			if errno == 0 {
				limit := int(n) * 8
				if limit <= 0 || limit > len(keyBits)*8 {
					limit = len(keyBits) * 8
				}
				for k := 0; k < limit; k++ {
					if bitSet(keyBits[:], k) {
						_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, uintptr(ufd), uiSetKeyBit, uintptr(k))
					}
				}
			}
		case evRel:
			var relBits [8]byte
			n, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(srcFd), eviocGBit(evRel, uintptr(len(relBits))), uintptr(unsafe.Pointer(&relBits[0])))
			if errno == 0 {
				limit := int(n) * 8
				if limit <= 0 || limit > len(relBits)*8 {
					limit = len(relBits) * 8
				}
				for r := 0; r < limit; r++ {
					if bitSet(relBits[:], r) {
						_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, uintptr(ufd), uiSetRelBit, uintptr(r))
					}
				}
			}
		case evAbs:
			var absBits [8]byte
			n, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(srcFd), eviocGBit(evAbs, uintptr(len(absBits))), uintptr(unsafe.Pointer(&absBits[0])))
			if errno == 0 {
				limit := int(n) * 8
				if limit > 64 {
					limit = 64
				}
				for a := 0; a < limit; a++ {
					if bitSet(absBits[:], a) {
						_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, uintptr(ufd), uiSetAbsBit, uintptr(a))
						var info inputAbsInfo
						if _, _, e2 := syscall.Syscall(syscall.SYS_IOCTL, uintptr(srcFd), eviocGAbs(uintptr(a)), uintptr(unsafe.Pointer(&info))); e2 == 0 {
							udev.AbsMin[a] = info.Minimum
							udev.AbsMax[a] = info.Maximum
							udev.AbsFuzz[a] = info.Fuzz
							udev.AbsFlat[a] = info.Flat
						}
					}
				}
			}
		}
	}

	rawDev := (*[unsafe.Sizeof(udev)]byte)(unsafe.Pointer(&udev))[:]
	if _, err := syscall.Write(ufd, rawDev); err != nil {
		return -1, fmt.Errorf("write uinput_user_dev: %w", err)
	}
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(ufd), uiDevCreate, 0); errno != 0 {
		return -1, fmt.Errorf("UI_DEV_CREATE: %v", errno)
	}
	ok = true
	return ufd, nil
}

func (m *MagicWatcher) runOnce(ctx context.Context) error {
	devPath, err := findMagicRemoteDevice()
	if err != nil {
		return err
	}

	srcFd, err := syscall.Open(devPath, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", devPath, err)
	}

	uinputFd := -1
	grabbed := false

	if m.grab {
		ufd, uerr := createCloneUinput(srcFd)
		if uerr != nil {
			log.Printf("magic-voice: uinput clone failed (%v), falling back to passive mode", uerr)
		} else {
			uinputFd = ufd
			// Give udev + surface-manager a moment to attach to the new virtual device.
			time.Sleep(300 * time.Millisecond)
			if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(srcFd), eviocGrab, 1); errno != 0 {
				log.Printf("magic-voice: EVIOCGRAB failed (%v), falling back to passive mode", errno)
				_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, uintptr(uinputFd), uiDevDestroy, 0)
				_ = syscall.Close(uinputFd)
				uinputFd = -1
			} else {
				grabbed = true
			}
		}
	}

	m.mu.Lock()
	m.active = true
	m.devicePath = devPath
	m.grabbed = grabbed
	m.lastError = ""
	m.mu.Unlock()

	log.Printf("magic-voice: watching %s (%s) for Alexa button (code=%d, grabbed=%v)", devPath, targetDeviceName, alexaKeyCode, grabbed)
	m.prewarmOverlay(ctx)

	done := make(chan struct{})
	var closeOnce sync.Once
	cleanup := func() {
		closeOnce.Do(func() {
			if grabbed {
				_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, uintptr(srcFd), eviocGrab, 0)
			}
			_ = syscall.Close(srcFd)
			if uinputFd >= 0 {
				_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, uintptr(uinputFd), uiDevDestroy, 0)
				_ = syscall.Close(uinputFd)
			}
			m.mu.Lock()
			m.active = false
			m.grabbed = false
			m.mu.Unlock()
		})
	}
	defer cleanup()
	defer close(done)

	go func() {
		select {
		case <-ctx.Done():
			cleanup()
		case <-done:
		}
	}()

	// 32-bit ARM Linux input_event is 16 bytes: sec(4) + usec(4) + type(2) + code(2) + value(4).
	const evSize = 16
	buf := make([]byte, evSize*16)
	droppedAlexa := false

	for {
		n, rerr := syscall.Read(srcFd, buf)
		if rerr != nil {
			if rerr == syscall.EINTR {
				continue
			}
			return fmt.Errorf("read %s: %w", devPath, rerr)
		}
		for off := 0; off+evSize <= n; off += evSize {
			ev := buf[off : off+evSize]
			evType := binary.LittleEndian.Uint16(ev[8:10])
			evCode := binary.LittleEndian.Uint16(ev[10:12])
			evVal := int32(binary.LittleEndian.Uint32(ev[12:16]))

			if evType == evKey && evCode == alexaKeyCode {
				droppedAlexa = true
				switch evVal {
				case 1:
					m.handleAlexaPress(ctx)
				case 0:
					m.handleAlexaRelease()
				}
				continue
			}
			if droppedAlexa && evType == evSyn && evCode == 0 {
				droppedAlexa = false
				continue
			}
			droppedAlexa = false

			if grabbed && uinputFd >= 0 {
				_, _ = syscall.Write(uinputFd, ev)
			}
		}
	}
}

func (m *MagicWatcher) handleAlexaPress(ctx context.Context) {
	m.mu.Lock()
	if m.recording {
		// Second press while recording stops capture early (if > 600ms into recording).
		if time.Since(m.pressedAt) > 600*time.Millisecond && m.stopCh != nil {
			ch := m.stopCh
			m.stopCh = nil
			m.mu.Unlock()
			close(ch)
			return
		}
		m.mu.Unlock()
		return
	}
	// Cancel any previous slow in-flight command immediately so pressing Alexa never feels locked out!
	if m.cancelRun != nil {
		m.cancelRun()
		m.cancelRun = nil
	}
	stopCh := make(chan struct{})
	m.recording = true
	m.pressedAt = time.Now()
	m.stopCh = stopCh
	m.sessionSeq++
	seq := m.sessionSeq
	m.lastTrigger = time.Now()
	m.mu.Unlock()

	go m.captureAndRun(ctx, seq, stopCh)
}

func (m *MagicWatcher) handleAlexaRelease() {
	m.mu.Lock()
	if !m.recording || m.stopCh == nil {
		m.mu.Unlock()
		return
	}
	heldFor := time.Since(m.pressedAt)
	ch := m.stopCh
	if heldFor < 550*time.Millisecond {
		// Short tap -> hands-free mode with automatic silence detection.
		m.mu.Unlock()
		return
	}
	m.stopCh = nil
	m.mu.Unlock()

	// Hold-to-talk mode -> keep a tiny 350ms trailing tail so the last word isn't clipped.
	go func() {
		time.Sleep(350 * time.Millisecond)
		close(ch)
	}()
}

func (m *MagicWatcher) captureAndRun(rootCtx context.Context, seq uint64, stopCh <-chan struct{}) {
	defer func() {
		m.mu.Lock()
		m.recording = false
		m.stopCh = nil
		m.mu.Unlock()
	}()

	if m.store.IsPaused() {
		m.toast("TV AI pausado")
		return
	}
	if !m.store.HasActiveAIKey() {
		m.toast("TV AI: configure uma API Key em /remote")
		return
	}

	overlayOK := m.showOverlay(UIEvent{State: "listening", Label: "Ouvindo...", Level: 0.1})
	if !overlayOK {
		m.toast("Ouvindo...")
	}
	log.Printf("magic-voice: Alexa button pressed, starting Magic Remote mic stream (overlay=%v)", overlayOK)

	// Start voiceinput streaming (retry briefly in case remote HID is waking up).
	var sockPath string
	var err error
	for attempt := 0; attempt < 4; attempt++ {
		sctx, cancel := context.WithTimeout(rootCtx, 3*time.Second)
		sockPath, err = m.luna.VoiceStartStreaming(sctx, "remote")
		cancel()
		if err == nil && sockPath != "" {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if err != nil {
		log.Printf("magic-voice: startStreaming failed: %v", err)
		m.setLastError("startStreaming: " + err.Error())
		if overlayOK {
			m.hub.Publish(UIEvent{State: "error", Label: "Microfone do controle indisponível"})
			m.scheduleCloseOverlay(seq, 2200*time.Millisecond)
		} else {
			m.toast("TV AI: microfone do controle indisponivel")
		}
		return
	}

	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = m.luna.VoiceStopStreaming(sctx, "remote")
	}()

	// Connect to local Unix socket exposed by voiceinput_hidraw.
	var conn net.Conn
	for attempt := 0; attempt < 5; attempt++ {
		conn, err = net.DialTimeout("unix", sockPath, 1500*time.Millisecond)
		if err == nil {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	if err != nil {
		log.Printf("magic-voice: dial %s failed: %v", sockPath, err)
		m.setLastError("dial socket: " + err.Error())
		if overlayOK {
			m.hub.Publish(UIEvent{State: "error", Label: "Erro ao abrir áudio do controle"})
			m.scheduleCloseOverlay(seq, 2200*time.Millisecond)
		} else {
			m.toast("TV AI: erro ao abrir audio do controle")
		}
		return
	}

	var onLevel func(float64)
	if overlayOK {
		onLevel = func(lvl float64) {
			m.hub.Publish(UIEvent{State: "listening", Label: "Ouvindo...", Level: lvl})
		}
	}
	pcm, peakRMS, heardSpeech, firstHex, dur := recordPCMFromSocket(rootCtx, conn, stopCh, onLevel)
	_ = conn.Close()

	// Audio capture is done: release recording lock immediately so a new Alexa press can cancel a slow run.
	m.mu.Lock()
	m.recording = false
	m.stopCh = nil
	m.mu.Unlock()

	log.Printf("magic-voice: captured %d bytes in %dms (peakRMS=%.0f heardSpeech=%v first16=%s)",
		len(pcm), dur.Milliseconds(), peakRMS, heardSpeech, firstHex)

	if len(pcm) < 3200 || (!heardSpeech && peakRMS < 260) {
		m.setLastError(fmt.Sprintf("no audio captured (bytes=%d peakRMS=%.0f heardSpeech=%v)", len(pcm), peakRMS, heardSpeech))
		if overlayOK {
			m.hub.Publish(UIEvent{State: "error", Label: "Não ouvi nenhum comando"})
			m.scheduleCloseOverlay(seq, 2000*time.Millisecond)
		} else {
			m.toast("TV AI: nao ouvi nenhum comando")
		}
		return
	}

	wav := buildWAV(pcm, 16000, 1, 16)
	_ = os.WriteFile("/tmp/last_voice.wav", wav, 0o600)

	if overlayOK {
		m.hub.Publish(UIEvent{State: "processing", Label: "Pensando..."})
	} else {
		m.toast("Processando...")
	}
	runCtx, cancel := context.WithTimeout(rootCtx, 42*time.Second)
	m.mu.Lock()
	if m.sessionSeq != seq {
		m.mu.Unlock()
		cancel()
		return
	}
	m.cancelRun = cancel
	m.mu.Unlock()
	defer func() {
		cancel()
		m.mu.Lock()
		if m.sessionSeq == seq {
			m.cancelRun = nil
		}
		m.mu.Unlock()
	}()

	var onProgress func(string)
	if overlayOK {
		onProgress = func(label string) {
			m.mu.Lock()
			same := m.sessionSeq == seq
			m.mu.Unlock()
			if !same {
				return
			}
			m.hub.Publish(UIEvent{State: "processing", Label: label})
		}
	}

	res, err := m.agent.RunAudioWithProgress(runCtx, "magic-remote", wav, "audio/wav", overlayOK, onProgress)
	if err != nil {
		// If cancelled by a newer Alexa press, exit silently without clobbering the new session.
		m.mu.Lock()
		stale := m.sessionSeq != seq
		m.mu.Unlock()
		if stale {
			return
		}
		log.Printf("magic-voice: flash agent failed: %v", err)
		m.setLastError(err.Error())
		if overlayOK {
			m.hub.Publish(UIEvent{State: "error", Label: "Erro: " + truncate(err.Error(), 90)})
			m.scheduleCloseOverlay(seq, 3200*time.Millisecond)
		} else {
			m.toast("TV AI erro: " + truncate(err.Error(), 80))
		}
		return
	}

	m.mu.Lock()
	if m.sessionSeq != seq {
		m.mu.Unlock()
		return
	}
	m.lastCommand = res.Reply
	m.lastError = ""
	m.mu.Unlock()

	actSummary := make([]string, 0, len(res.Actions))
	for _, a := range res.Actions {
		actSummary = append(actSummary, fmt.Sprintf("%s(%s:%dms)", a.Tool, a.Summary, a.DurationMs))
	}
	log.Printf("magic-voice: done in %dms -> %q [%s]", res.TotalMs, res.Reply, strings.Join(actSummary, ", "))

	if overlayOK {
		layout := "pill"
		maxChars := 280
		if useSideCard(res.Reply) {
			layout = "sidecard"
			maxChars = 900
		}
		m.hub.Publish(UIEvent{State: "done", Layout: layout, Label: truncate(res.Reply, maxChars)})
		m.scheduleCloseOverlay(seq, doneOverlayDelay(res.Reply))
	}
}

func recordPCMFromSocket(ctx context.Context, conn net.Conn, stopCh <-chan struct{}, onLevel func(float64)) (pcm []byte, peakRMS float64, heardSpeech bool, firstHex string, dur time.Duration) {
	started := time.Now()
	var buf bytes.Buffer
	buf.Grow(16000 * 2 * 6)
	tmp := make([]byte, 1920) // ~60ms at 16kHz 16-bit mono for silky live waveform updates

	const (
		speechThreshold = 320.0
		trailingSilence = 800 * time.Millisecond
		noSpeechTimeout = 4500 * time.Millisecond
		maxCaptureTime  = 7500 * time.Millisecond
	)

	lastSpeech := started
	lastUIEmit := time.Time{}

	for {
		select {
		case <-ctx.Done():
			return buf.Bytes(), peakRMS, heardSpeech, firstHex, time.Since(started)
		case <-stopCh:
			return buf.Bytes(), peakRMS, heardSpeech, firstHex, time.Since(started)
		default:
		}

		elapsed := time.Since(started)
		if elapsed >= maxCaptureTime {
			break
		}
		if heardSpeech && time.Since(lastSpeech) >= trailingSilence {
			break
		}
		if !heardSpeech && elapsed >= noSpeechTimeout {
			break
		}

		_ = conn.SetReadDeadline(time.Now().Add(120 * time.Millisecond))
		n, err := conn.Read(tmp)
		if n > 0 {
			chunk := tmp[:n]
			if firstHex == "" {
				lim := 16
				if n < lim {
					lim = n
				}
				firstHex = hex.EncodeToString(chunk[:lim])
			}
			buf.Write(chunk)

			rms := chunkRMS16LE(chunk)
			if rms > peakRMS {
				peakRMS = rms
			}
			if rms >= speechThreshold {
				heardSpeech = true
				lastSpeech = time.Now()
			}
			if onLevel != nil && time.Since(lastUIEmit) >= 65*time.Millisecond {
				// Smooth sqrt curve maps typical speech RMS (300..12000) into 0.12..1.0
				norm := math.Sqrt(rms / 12000.0)
				if norm < 0.08 {
					norm = 0.08
				}
				if norm > 1.0 {
					norm = 1.0
				}
				onLevel(norm)
				lastUIEmit = time.Now()
			}
		}
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			break
		}
	}

	return buf.Bytes(), peakRMS, heardSpeech, firstHex, time.Since(started)
}

func chunkRMS16LE(b []byte) float64 {
	samples := len(b) / 2
	if samples == 0 {
		return 0
	}
	var sumSq float64
	for i := 0; i+1 < len(b); i += 2 {
		s := float64(int16(binary.LittleEndian.Uint16(b[i : i+2])))
		sumSq += s * s
	}
	return math.Sqrt(sumSq / float64(samples))
}

func buildWAV(pcm []byte, sampleRate, channels, bitsPerSample int) []byte {
	byteRate := sampleRate * channels * (bitsPerSample / 8)
	blockAlign := channels * (bitsPerSample / 8)
	dataSize := len(pcm)
	out := make([]byte, 44+dataSize)

	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(36+dataSize))
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(out[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(out[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(out[28:32], uint32(byteRate))
	binary.LittleEndian.PutUint16(out[32:34], uint16(blockAlign))
	binary.LittleEndian.PutUint16(out[34:36], uint16(bitsPerSample))
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uint32(dataSize))
	copy(out[44:], pcm)
	return out
}

func (m *MagicWatcher) toast(msg string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = m.luna.ShowToast(ctx, msg)
	}()
}

func truncate(s string, max int) string {
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "`", "")
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "..."
}
