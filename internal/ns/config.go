package ns

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"gopkg.in/yaml.v3"
)

const (
	BaseURL     = "https://www.nodeseek.com"
	RSSURL      = "https://rss.nodeseek.com/"
	DefaultIcon = "https://www.nodeseek.com/static/image/favicon/android-chrome-192x192.png"
)

type Config struct {
	Cookie string `yaml:"cookie"`
	MyUID  int    `yaml:"my_uid"`
	Proxy  string `yaml:"proxy"`

	Bark struct {
		URL        string `yaml:"url"`
		EncryptKey string `yaml:"encrypt_key"`
		Group      string `yaml:"group"`
		Icon       string `yaml:"icon"`
	} `yaml:"bark"`

	Checkin struct {
		Enabled       bool   `yaml:"enabled"`
		Random        bool   `yaml:"random"`
		Time          string `yaml:"time"`
		JitterMinutes int    `yaml:"jitter_minutes"`
	} `yaml:"checkin"`

	DM struct {
		Enabled         bool `yaml:"enabled"`
		IntervalSeconds int  `yaml:"interval_seconds"`
		IncludeSystem   bool `yaml:"include_system"`
	} `yaml:"dm"`

	RSS struct {
		Enabled         bool     `yaml:"enabled"`
		Archive         bool     `yaml:"archive"`
		IntervalSeconds int      `yaml:"interval_seconds"`
		Rules           []string `yaml:"rules"`
		Blocked         []string `yaml:"blocked"`
		Boards          []string `yaml:"boards"`
	} `yaml:"rss"`

	API struct {
		Enabled bool   `yaml:"enabled"`
		Listen  string `yaml:"listen"`
		APIKey  string `yaml:"api_key"`
	} `yaml:"api"`
}

func LoadConfig(path string) (Config, error) {
	var cfg Config
	cfg.Bark.Group = "NodeSeek"
	cfg.Bark.Icon = DefaultIcon
	cfg.Checkin.Enabled = true
	cfg.Checkin.Random = true
	cfg.Checkin.Time = "08:30"
	cfg.Checkin.JitterMinutes = 30
	cfg.DM.Enabled = true
	cfg.DM.IntervalSeconds = 120
	cfg.DM.IncludeSystem = true
	cfg.RSS.Enabled = true
	cfg.RSS.Archive = true
	cfg.RSS.IntervalSeconds = 60
	cfg.API.Enabled = true
	cfg.API.Listen = ":8792"

	raw, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return cfg, err
	}
	if cfg.Bark.Group == "" {
		cfg.Bark.Group = "NodeSeek"
	}
	if cfg.DM.IntervalSeconds < 30 {
		cfg.DM.IntervalSeconds = 30
	}
	if cfg.RSS.IntervalSeconds < 30 {
		cfg.RSS.IntervalSeconds = 30
	}
	return cfg, nil
}

type State struct {
	mu              sync.Mutex
	path            string
	Cookie          string   `json:"cookie,omitempty"`
	CookieUpdatedAt string   `json:"cookie_updated_at,omitempty"`
	MyUID           int      `json:"my_uid,omitempty"`
	LastCheckinDate string   `json:"last_checkin_date,omitempty"`
	DMInitialized   bool     `json:"dm_initialized"`
	DMCursor        int64    `json:"dm_cursor"`
	DMFailCount     int      `json:"dm_fail_count"`
	DMAlerted       bool     `json:"dm_alerted"`
	RSSInitialized  bool     `json:"rss_initialized"`
	RSSSeen         []string `json:"rss_seen,omitempty"`
}

func LoadState(path string) (*State, error) {
	s := &State{path: path}
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, s); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *State) Update(fn func(*State)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s)
	if len(s.RSSSeen) > 500 {
		s.RSSSeen = s.RSSSeen[:500]
	}
	if dir := filepath.Dir(s.path); dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o755)
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
