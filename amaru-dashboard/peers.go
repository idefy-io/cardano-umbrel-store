package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Kernel snapshot written by the node entrypoint collector (ss or /proc/net/tcp).
// Same shape as idefy-cardano-relay's peers-snapshot.json.
type rawPeer struct {
	IP        string   `json:"ip"`
	Port      int      `json:"port"`
	LocalPort int      `json:"localPort"`
	Direction string   `json:"direction"`
	RttMs     *float64 `json:"rttMs"`
	State     string   `json:"state"`
}

type rawPeersSnapshot struct {
	CollectedAt string    `json:"collectedAt"`
	Source      string    `json:"source"`
	Peers       []rawPeer `json:"peers"`
}

type peerEntry struct {
	ID        string   `json:"id"`
	Label     string   `json:"label"`
	IP        string   `json:"ip"`
	Port      int      `json:"port"`
	Direction string   `json:"direction"` // "out" | "in"
	Code      string   `json:"code"`
	Region    string   `json:"region"`
	Lat       *float64 `json:"lat"`
	Lon       *float64 `json:"lon"`
	Mapped    bool     `json:"mapped"`
	RttMs     *float64 `json:"rttMs"`
	State     string   `json:"state"`
	Source    string   `json:"source,omitempty"`
}

type relayLoc struct {
	Label  string  `json:"label"`
	Region string  `json:"region"`
	Lat    float64 `json:"lat"`
	Lon    float64 `json:"lon"`
}

type peersSummary struct {
	Hot      *int64 `json:"hot"`
	Warm     *int64 `json:"warm"`
	Cold     *int64 `json:"cold"`
	Inbound  *int64 `json:"inbound,omitempty"`
	Outbound *int64 `json:"outbound,omitempty"`
}

type peerBundle struct {
	List   []peerEntry
	Median *float64
	Out    int
	In     int
	AgeSec *int64
	Source string
	Note   string
}

func loadPeerSnapshot(path string, listenPort int) peerBundle {
	b, err := os.ReadFile(path)
	if err != nil {
		return peerBundle{List: []peerEntry{}, Source: ""}
	}
	var snap rawPeersSnapshot
	if err := json.Unmarshal(b, &snap); err != nil {
		return peerBundle{List: []peerEntry{}, Source: ""}
	}

	var ageSec *int64
	if snap.CollectedAt != "" {
		if t, err := time.Parse(time.RFC3339, snap.CollectedAt); err == nil {
			a := int64(time.Since(t).Seconds())
			if a < 0 {
				a = 0
			}
			ageSec = &a
		}
	}

	seen := make(map[pkey]rawPeer, len(snap.Peers))
	for _, p := range snap.Peers {
		ip := strings.TrimSpace(p.IP)
		if ip == "" || skipPeerIP(ip) {
			continue
		}
		dir := normalizeDir(p.Direction, p.LocalPort, listenPort)
		k := pkey{ip: ip, port: p.Port, dir: dir}
		if prev, ok := seen[k]; ok {
			if prev.RttMs == nil && p.RttMs != nil {
				p.IP = ip
				p.Direction = dir
				seen[k] = p
			}
			continue
		}
		p.IP = ip
		p.Direction = dir
		seen[k] = p
	}

	src := strings.TrimSpace(snap.Source)
	if src == "" {
		src = "peers-snapshot.json"
	}
	list := enrichRawPeers(seen, src)
	outCnt, inCnt := countDirs(list)
	return peerBundle{
		List:   list,
		Median: medianRTT(list),
		Out:    outCnt,
		In:     inCnt,
		AgeSec: ageSec,
		Source: src,
	}
}

func enrichRawPeers(seen map[pkey]rawPeer, src string) []peerEntry {
	list := make([]peerEntry, 0, len(seen))
	for _, p := range seen {
		g := lookupGeoIP(p.IP)
		var rttCopy *float64
		if p.RttMs != nil && !math.IsNaN(*p.RttMs) && *p.RttMs >= 0 {
			v := math.Round(*p.RttMs*10) / 10
			rttCopy = &v
		}
		st := p.State
		if st == "" {
			st = "established"
		}
		list = append(list, peerEntry{
			IP:        p.IP,
			Port:      p.Port,
			Direction: p.Direction,
			Code:      g.Code,
			Region:    g.Region,
			Lat:       g.Lat,
			Lon:       g.Lon,
			Mapped:    g.Mapped,
			RttMs:     rttCopy,
			State:     st,
			Source:    src,
		})
	}
	assignPeerIDs(list)
	return list
}

type pkey struct {
	ip   string
	port int
	dir  string
}

func enrichLogPeers(obs []observedPeer) []peerEntry {
	seen := make(map[pkey]observedPeer, len(obs))
	for _, p := range obs {
		if p.IP == "" || skipPeerIP(p.IP) {
			continue
		}
		dir := p.Direction
		if dir != "in" {
			dir = "out"
		}
		k := pkey{ip: p.IP, port: p.Port, dir: dir}
		if prev, ok := seen[k]; ok {
			if p.SeenAt.After(prev.SeenAt) {
				seen[k] = p
			}
			continue
		}
		seen[k] = p
	}
	list := make([]peerEntry, 0, len(seen))
	for _, p := range seen {
		g := lookupGeoIP(p.IP)
		list = append(list, peerEntry{
			IP:        p.IP,
			Port:      p.Port,
			Direction: p.Direction,
			Code:      g.Code,
			Region:    g.Region,
			Lat:       g.Lat,
			Lon:       g.Lon,
			Mapped:    g.Mapped,
			State:     "observed",
			Source:    "amaru.ndjson",
		})
	}
	assignPeerIDs(list)
	return list
}

func assignPeerIDs(list []peerEntry) {
	sort.Slice(list, func(i, j int) bool {
		ri, rj := list[i].RttMs, list[j].RttMs
		if ri != nil && rj != nil && *ri != *rj {
			return *ri < *rj
		}
		if ri != nil && rj == nil {
			return true
		}
		if ri == nil && rj != nil {
			return false
		}
		if list[i].IP != list[j].IP {
			return list[i].IP < list[j].IP
		}
		if list[i].Port != list[j].Port {
			return list[i].Port < list[j].Port
		}
		return list[i].Direction < list[j].Direction
	})
	codeCounts := make(map[string]int)
	for i := range list {
		c := list[i].Code
		if c == "" {
			c = "EXT"
			list[i].Code = c
		}
		codeCounts[c]++
		id := fmt.Sprintf("%s-%02d", c, codeCounts[c])
		list[i].ID = id
		list[i].Label = id
	}
}

func countDirs(list []peerEntry) (outCnt, inCnt int) {
	for _, p := range list {
		if p.Direction == "in" {
			inCnt++
		} else {
			outCnt++
		}
	}
	return
}

func medianRTT(list []peerEntry) *float64 {
	rtts := make([]float64, 0, len(list))
	for _, p := range list {
		if p.RttMs != nil && !math.IsNaN(*p.RttMs) && *p.RttMs >= 0 {
			rtts = append(rtts, *p.RttMs)
		}
	}
	if len(rtts) == 0 {
		return nil
	}
	sort.Float64s(rtts)
	var m float64
	mid := len(rtts) / 2
	if len(rtts)%2 == 1 {
		m = rtts[mid]
	} else {
		m = (rtts[mid-1] + rtts[mid]) / 2
	}
	m = math.Round(m*10) / 10
	return &m
}

func normalizeDir(dir string, localPort, listenPort int) string {
	if strings.EqualFold(dir, "in") {
		return "in"
	}
	if strings.EqualFold(dir, "out") {
		return "out"
	}
	if listenPort > 0 && localPort == listenPort {
		return "in"
	}
	return "out"
}

func skipPeerIP(ipStr string) bool {
	ip := net.ParseIP(strings.TrimSpace(ipStr))
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
		return true
	}
	// Docker/LAN addresses are not public Cardano relays (and would include the
	// dashboard's own TCP probe of node:3001). Keep them off the globe.
	if ip.IsPrivate() {
		return true
	}
	return false
}

// parsePeerEndpoint accepts "1.2.3.4:3001", "[2001:db8::1]:3001",
// and "2001:db8::1:3001" (last colon is the port). Hostnames are rejected.
func parsePeerEndpoint(s string) (ip string, port int, ok bool) {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, `"'`)
	if s == "" {
		return "", 0, false
	}
	host, portStr, err := net.SplitHostPort(s)
	if err != nil {
		// Bare IPv4/IPv6 with a trailing :port that SplitHostPort missed,
		// or an IPv6 without brackets. Try last-colon split for IPv4-looking
		// values only; IPv6 without brackets is ambiguous.
		if strings.Count(s, ":") == 1 && !strings.Contains(s, "]") {
			i := strings.LastIndexByte(s, ':')
			host, portStr = s[:i], s[i+1:]
		} else {
			return "", 0, false
		}
	}
	host = strings.TrimPrefix(host, "::ffff:")
	parsed := net.ParseIP(host)
	if parsed == nil {
		return "", 0, false
	}
	if parsed.IsLoopback() || parsed.IsUnspecified() || parsed.IsMulticast() || parsed.IsLinkLocalUnicast() {
		return "", 0, false
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p <= 0 || p > 65535 {
		return "", 0, false
	}
	if v4 := parsed.To4(); v4 != nil {
		return v4.String(), p, true
	}
	return parsed.String(), p, true
}

func mergePeerBundles(snap peerBundle, fromLogs []peerEntry) peerBundle {
	// A fresh snapshot (even empty) is the live kernel view. Logs are a
	// fallback when the collector has not written yet, or as extra IPs
	// only when the snapshot is missing.
	// Collector writes every 5s. 90s matches the tip "live" window in main.go
	// so a brief stall does not flip the globe to stale log IPs.
	const peerSnapshotFreshSeconds int64 = 90
	fresh := snap.Source != "" && (snap.AgeSec == nil || *snap.AgeSec < peerSnapshotFreshSeconds)
	if fresh {
		if len(snap.List) == 0 {
			snap.Note = "Kernel TCP snapshot is live and currently empty (0 established P2P sockets)."
		} else {
			snap.Note = "Peer IPs from live kernel TCP sockets in the Amaru node container."
		}
		return snap
	}
	if len(fromLogs) > 0 {
		outCnt, inCnt := countDirs(fromLogs)
		return peerBundle{
			List:   fromLogs,
			Median: medianRTT(fromLogs),
			Out:    outCnt,
			In:     inCnt,
			Source: "amaru.ndjson",
			Note:   "Peer IPs parsed from Amaru JSON logs (manager.peer.connect). Kernel snapshot not yet available.",
		}
	}
	if snap.Source != "" {
		snap.Note = "Kernel TCP snapshot is stale or empty; no live peer IPs in recent Amaru logs either."
		return snap
	}
	return peerBundle{
		List:   []peerEntry{},
		Source: "",
		Note:   "No live peer IPs yet. Waiting for kernel sockets (peers-snapshot.json) or Amaru connect log lines.",
	}
}

func ptrInt64(n int) *int64 {
	v := int64(n)
	return &v
}
