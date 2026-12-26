package main

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	NetworkPreview = "preview"
	NetworkMainnet = "mainnet"
	NetworkPreprod = "preprod"
	NetworkCustom  = "custom"
)

type NetworkPreset struct {
	ID              string `json:"id"`
	Label           string `json:"label"`
	Badge           string `json:"badge"`
	DefaultWSURL    string `json:"defaultWsUrl"`
	DefaultHTTPURL  string `json:"defaultHttpUrl"`
	RequiresToken   bool   `json:"requiresToken"`
	ProviderNote    string `json:"providerNote"`
	ExplorerBaseURL string `json:"explorerBaseUrl"`
}

var NetworkPresets = []NetworkPreset{
	{
		ID:              NetworkPreview,
		Label:           "Midnight Preview",
		Badge:           "Practice network · No setup",
		DefaultWSURL:    "wss://rpc.preview.midnight.network",
		DefaultHTTPURL:  "https://rpc.preview.midnight.network",
		RequiresToken:   false,
		ProviderNote:    "Preview is Midnight's practice network, where new features get tried first. It works right away with no setup.",
		ExplorerBaseURL: "https://midnight-preview.subscan.io",
	},
	{
		ID:              NetworkMainnet,
		Label:           "Midnight Mainnet",
		Badge:           "Real live network · Free Blockfrost key",
		DefaultWSURL:    "wss://rpc.midnight-mainnet.blockfrost.io",
		DefaultHTTPURL:  "https://rpc.midnight-mainnet.blockfrost.io",
		RequiresToken:   true,
		ProviderNote:    "Mainnet is the real, live Midnight network. To watch it, add a free Blockfrost key made for Mainnet. Follow the steps below.",
		ExplorerBaseURL: "https://midnight.subscan.io",
	},
	{
		ID:              NetworkPreprod,
		Label:           "Midnight Preprod",
		Badge:           "Dress rehearsal · Free Blockfrost key",
		DefaultWSURL:    "wss://rpc.midnight-preprod.blockfrost.io",
		DefaultHTTPURL:  "https://rpc.midnight-preprod.blockfrost.io",
		RequiresToken:   true,
		ProviderNote:    "Preprod is Midnight's dress-rehearsal network, the final test run before changes go live. To watch it, add a free Blockfrost key made for Preprod. Follow the steps below.",
		ExplorerBaseURL: "https://midnight-preprod.subscan.io",
	},
	{
		ID:              NetworkCustom,
		Label:           "My Own Midnight Node",
		Badge:           "Advanced",
		DefaultWSURL:    "",
		DefaultHTTPURL:  "",
		RequiresToken:   false,
		ProviderNote:    "If you run your own Midnight node at home, enter its address below. Most people don't need this.",
		ExplorerBaseURL: "",
	},
}

func presetByID(id string) (NetworkPreset, bool) {
	for _, p := range NetworkPresets {
		if p.ID == id {
			return p, true
		}
	}
	return NetworkPreset{}, false
}

// StoredSettings is persisted on disk at /data/settings.json with 0600 perms.
type StoredSettings struct {
	Network         string `json:"network"`
	CustomRPCURL    string `json:"customRpcUrl,omitempty"`
	BlockfrostToken string `json:"blockfrostToken,omitempty"`
}

// PublicSettings is returned by GET /api/settings — never includes the raw token.
type PublicSettings struct {
	Network         string          `json:"network"`
	NetworkLabel    string          `json:"networkLabel"`
	ActiveWSURL     string          `json:"activeWsUrl"`
	ActiveHTTPURL   string          `json:"activeHttpUrl"`
	CustomRPCURL    string          `json:"customRpcUrl"`
	TokenSet        bool            `json:"tokenSet"`
	TokenMasked     string          `json:"tokenMasked"`
	RequiresToken   bool            `json:"requiresToken"`
	ExplorerBaseURL string          `json:"explorerBaseUrl"`
	Presets         []NetworkPreset `json:"presets"`
}

// UpdateSettingsRequest is accepted by POST /api/settings.
type UpdateSettingsRequest struct {
	Network         string  `json:"network"`
	CustomRPCURL    string  `json:"customRpcUrl"`
	BlockfrostToken *string `json:"blockfrostToken,omitempty"`
	ClearToken      bool    `json:"clearToken,omitempty"`
}

type SettingsStore struct {
	mu      sync.RWMutex
	path    string
	current StoredSettings
}

func NewSettingsStore(dataDir string) *SettingsStore {
	path := ""
	if dataDir != "" {
		path = filepath.Join(dataDir, "settings.json")
	}
	s := &SettingsStore{
		path: path,
		current: StoredSettings{
			Network: NetworkPreview,
		},
	}
	if path != "" {
		s.load()
	}
	return s
}

func (s *SettingsStore) load() {
	b, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var st StoredSettings
	if err := json.Unmarshal(b, &st); err != nil {
		return
	}
	if _, ok := presetByID(st.Network); !ok {
		st.Network = NetworkPreview
	}
	s.current = st
}

func (s *SettingsStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s.current, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func (s *SettingsStore) GetStored() StoredSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current
}

func (s *SettingsStore) GetPublic() PublicSettings {
	s.mu.RLock()
	st := s.current
	s.mu.RUnlock()

	preset, ok := presetByID(st.Network)
	if !ok {
		preset, _ = presetByID(NetworkPreview)
	}
	wsURL, httpURL := resolveEndpoints(st)
	return PublicSettings{
		Network:         preset.ID,
		NetworkLabel:    preset.Label,
		ActiveWSURL:     wsURL,
		ActiveHTTPURL:   httpURL,
		CustomRPCURL:    st.CustomRPCURL,
		TokenSet:        strings.TrimSpace(st.BlockfrostToken) != "",
		TokenMasked:     maskSecret(st.BlockfrostToken),
		RequiresToken:   preset.RequiresToken && strings.TrimSpace(st.CustomRPCURL) == "",
		ExplorerBaseURL: preset.ExplorerBaseURL,
		Presets:         NetworkPresets,
	}
}

func (s *SettingsStore) Update(req UpdateSettingsRequest) (PublicSettings, error) {
	netID := strings.TrimSpace(strings.ToLower(req.Network))
	if netID == "" {
		netID = NetworkPreview
	}
	if _, ok := presetByID(netID); !ok {
		return PublicSettings{}, errors.New("That network isn't available. Please choose one from the list.")
	}

	customURL := strings.TrimSpace(req.CustomRPCURL)
	if customURL != "" {
		if err := validateRPCURL(customURL); err != nil {
			return PublicSettings{}, err
		}
	}
	if netID == NetworkCustom && customURL == "" {
		return PublicSettings{}, errors.New("Please enter your Midnight node's address.")
	}

	s.mu.Lock()
	next := s.current
	next.Network = netID
	next.CustomRPCURL = customURL
	if req.ClearToken {
		next.BlockfrostToken = ""
	} else if req.BlockfrostToken != nil {
		tok := strings.TrimSpace(*req.BlockfrostToken)
		if tok != "" {
			next.BlockfrostToken = tok
		}
	}
	s.current = next
	err := s.saveLocked()
	s.mu.Unlock()
	if err != nil {
		return PublicSettings{}, errors.New("Couldn't save your settings. Please try again.")
	}
	return s.GetPublic(), nil
}

func validateRPCURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errBadAddress
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "ws", "wss":
	default:
		return errBadAddress
	}
	if u.Host == "" {
		return errBadAddress
	}
	return nil
}

var errBadAddress = errors.New("That address doesn't look right. It should start with ws://, wss://, http://, or https://.")

func resolveEndpoints(st StoredSettings) (wsURL, httpURL string) {
	if custom := strings.TrimSpace(st.CustomRPCURL); custom != "" {
		return deriveEndpointPair(custom)
	}
	preset, ok := presetByID(st.Network)
	if !ok {
		preset, _ = presetByID(NetworkPreview)
	}
	return preset.DefaultWSURL, preset.DefaultHTTPURL
}

func deriveEndpointPair(raw string) (wsURL, httpURL string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", raw
	}
	switch strings.ToLower(u.Scheme) {
	case "wss":
		h := *u
		h.Scheme = "https"
		return u.String(), h.String()
	case "ws":
		h := *u
		h.Scheme = "http"
		return u.String(), h.String()
	case "https":
		w := *u
		w.Scheme = "wss"
		return w.String(), u.String()
	case "http":
		w := *u
		w.Scheme = "ws"
		return w.String(), u.String()
	default:
		return "", raw
	}
}

func maskSecret(secret string) string {
	s := strings.TrimSpace(secret)
	if s == "" {
		return ""
	}
	if len(s) <= 6 {
		return "••••••"
	}
	return s[:3] + "••••" + s[len(s)-4:]
}
