package wol

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
)

const DefaultMoonlightHostsINI = "/media/developer/apps/usr/palm/applications/com.limelight.webos/conf/hosts.ini"

type HostInfo struct {
	Hostname  string `json:"hostname,omitempty"`
	MAC       string `json:"mac,omitempty"`
	Address   string `json:"address,omitempty"`
	Broadcast string `json:"broadcast,omitempty"`
	Source    string `json:"source,omitempty"`
}

// DiscoverMoonlightHost reads Moonlight's hosts.ini and returns the selected (or first) paired PC.
func DiscoverMoonlightHost(iniPath string) (HostInfo, bool) {
	if iniPath == "" {
		iniPath = DefaultMoonlightHostsINI
	}
	f, err := os.Open(iniPath)
	if err != nil {
		return HostInfo{}, false
	}
	defer f.Close()

	var hosts []HostInfo
	var cur *HostInfo
	var curSelected bool
	selectedIdx := -1

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			if cur != nil && cur.MAC != "" {
				if curSelected {
					selectedIdx = len(hosts)
				}
				hosts = append(hosts, *cur)
			}
			cur = &HostInfo{Source: "moonlight"}
			curSelected = false
			continue
		}
		if cur == nil {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(line[:eq]))
		v := strings.TrimSpace(line[eq+1:])
		switch k {
		case "mac":
			cur.MAC = v
		case "hostname":
			cur.Hostname = v
		case "address":
			cur.Address = v
		case "selected":
			curSelected = strings.EqualFold(v, "true") || v == "1"
		}
	}
	if cur != nil && cur.MAC != "" {
		if curSelected {
			selectedIdx = len(hosts)
		}
		hosts = append(hosts, *cur)
	}
	if len(hosts) == 0 {
		return HostInfo{}, false
	}
	chosen := hosts[0]
	if selectedIdx >= 0 && selectedIdx < len(hosts) {
		chosen = hosts[selectedIdx]
	}
	chosen.Broadcast = deriveSubnetBroadcast(chosen.Address)
	return chosen, true
}

func deriveSubnetBroadcast(addr string) string {
	host := addr
	if h, _, err := net.SplitHostPort(addr); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.TrimSpace(host)).To4()
	if ip == nil {
		return ""
	}
	return fmt.Sprintf("%d.%d.%d.255", ip[0], ip[1], ip[2])
}

// Send transmits standard 102-byte Wake-on-LAN magic packets (3 bursts) over UDP.
func Send(macStr, broadcastIP string) error {
	hw, err := net.ParseMAC(strings.TrimSpace(macStr))
	if err != nil {
		return fmt.Errorf("invalid MAC %q: %w", macStr, err)
	}
	if len(hw) != 6 {
		return fmt.Errorf("expected 6-byte Ethernet MAC, got %d bytes", len(hw))
	}

	packet := make([]byte, 102)
	for i := 0; i < 6; i++ {
		packet[i] = 0xFF
	}
	for i := 0; i < 16; i++ {
		copy(packet[6+i*6:], hw)
	}

	targets := make([]string, 0, 3)
	seen := map[string]bool{}
	addTarget := func(ip string, port int) {
		ip = strings.TrimSpace(ip)
		if ip == "" {
			return
		}
		addr := fmt.Sprintf("%s:%d", ip, port)
		if !seen[addr] {
			seen[addr] = true
			targets = append(targets, addr)
		}
	}
	if broadcastIP != "" {
		addTarget(broadcastIP, 9)
		addTarget(broadcastIP, 7)
	}
	addTarget("255.255.255.255", 9)

	var lastErr error
	sentAny := false
	for _, target := range targets {
		raddr, err := net.ResolveUDPAddr("udp4", target)
		if err != nil {
			lastErr = err
			continue
		}
		conn, err := net.DialUDP("udp4", nil, raddr)
		if err != nil {
			lastErr = err
			continue
		}
		for burst := 0; burst < 3; burst++ {
			if _, werr := conn.Write(packet); werr != nil {
				lastErr = werr
			} else {
				sentAny = true
			}
			if burst < 2 {
				time.Sleep(35 * time.Millisecond)
			}
		}
		_ = conn.Close()
	}
	if !sentAny && lastErr != nil {
		return fmt.Errorf("send WoL magic packet failed: %w", lastErr)
	}
	return nil
}
