// Package config loads and validates JSON configuration without environment surprises.
package config

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"time"
)

// Duration is a JSON string such as "250ms" or "5s".
type Duration time.Duration

func (d Duration) Value() time.Duration { return time.Duration(d) }

func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Duration(d).String())
}

func (d *Duration) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("duration must be a string: %w", err)
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return err
	}
	*d = Duration(parsed)
	return nil
}

type Config struct {
	DataDir        string   `json:"data_dir"`
	QueueCapacity  int      `json:"queue_capacity"`
	RecentCapacity int      `json:"recent_capacity"`
	HTTP           HTTP     `json:"http"`
	GRPC           GRPC     `json:"grpc"`
	TCP            TCP      `json:"tcp"`
	UDP            UDP      `json:"udp"`
	Upstream       Upstream `json:"upstream"`
}

type HTTP struct {
	Listen            string   `json:"listen"`
	ReadHeaderTimeout Duration `json:"read_header_timeout"`
	ReadTimeout       Duration `json:"read_timeout"`
	WriteTimeout      Duration `json:"write_timeout"`
	IdleTimeout       Duration `json:"idle_timeout"`
}

type GRPC struct {
	Enabled bool   `json:"enabled"`
	Listen  string `json:"listen"`
}

type TCP struct {
	Enabled        bool     `json:"enabled"`
	Listen         string   `json:"listen"`
	MaxEventBytes  int      `json:"max_event_bytes"`
	MaxConnections int      `json:"max_connections"`
	IdleTimeout    Duration `json:"idle_timeout"`
	FrameTimeout   Duration `json:"frame_timeout"`
}

type UDP struct {
	Enabled       bool     `json:"enabled"`
	Listen        string   `json:"listen"`
	MaxEventBytes int      `json:"max_event_bytes"`
	ReadTimeout   Duration `json:"read_timeout"`
}

type Upstream struct {
	Enabled        bool     `json:"enabled"`
	URL            string   `json:"url"`
	Timeout        Duration `json:"timeout"`
	InitialBackoff Duration `json:"initial_backoff"`
	MaxBackoff     Duration `json:"max_backoff"`
}

func Default() Config {
	return Config{
		DataDir: "./data", QueueCapacity: 1000, RecentCapacity: 2000,
		HTTP:     HTTP{Listen: "127.0.0.1:8080", ReadHeaderTimeout: Duration(5 * time.Second), ReadTimeout: Duration(10 * time.Second), WriteTimeout: Duration(15 * time.Second), IdleTimeout: Duration(60 * time.Second)},
		GRPC:     GRPC{Enabled: true, Listen: "127.0.0.1:9090"},
		TCP:      TCP{Enabled: true, Listen: "127.0.0.1:10000", MaxEventBytes: 256 * 1024, MaxConnections: 64, IdleTimeout: Duration(5 * time.Minute), FrameTimeout: Duration(30 * time.Second)},
		UDP:      UDP{Enabled: false, Listen: "127.0.0.1:10001", MaxEventBytes: 65507, ReadTimeout: Duration(time.Second)},
		Upstream: Upstream{Enabled: true, URL: "http://127.0.0.1:9091/v1/events", Timeout: Duration(3 * time.Second), InitialBackoff: Duration(500 * time.Millisecond), MaxBackoff: Duration(10 * time.Second)},
	}
}

// Load applies defaults first, then the JSON object's supplied fields.
func Load(path string) (Config, error) {
	cfg := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c Config) Validate() error {
	if c.DataDir == "" {
		return fmt.Errorf("data_dir is required")
	}
	if c.QueueCapacity < 1 || c.QueueCapacity > 1_000_000 {
		return fmt.Errorf("queue_capacity must be within [1,1000000]")
	}
	if c.RecentCapacity < c.QueueCapacity || c.RecentCapacity > 2_000_000 {
		return fmt.Errorf("recent_capacity must be >= queue_capacity and <= 2000000")
	}
	for name, address := range map[string]string{"http.listen": c.HTTP.Listen, "grpc.listen": c.GRPC.Listen, "tcp.listen": c.TCP.Listen, "udp.listen": c.UDP.Listen} {
		if err := validateAddress(address); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	if c.TCP.MaxEventBytes < 1024 || c.TCP.MaxEventBytes > 4*1024*1024 {
		return fmt.Errorf("tcp.max_event_bytes must be within [1024,4194304]")
	}
	if c.UDP.MaxEventBytes < 1024 || c.UDP.MaxEventBytes > 65535 {
		return fmt.Errorf("udp.max_event_bytes must be within [1024,65535]")
	}
	if c.TCP.MaxConnections < 1 || c.TCP.MaxConnections > 10000 {
		return fmt.Errorf("tcp.max_connections must be within [1,10000]")
	}
	for name, d := range map[string]Duration{
		"http.read_header_timeout": c.HTTP.ReadHeaderTimeout, "http.read_timeout": c.HTTP.ReadTimeout,
		"http.write_timeout": c.HTTP.WriteTimeout, "http.idle_timeout": c.HTTP.IdleTimeout,
		"tcp.idle_timeout": c.TCP.IdleTimeout, "tcp.frame_timeout": c.TCP.FrameTimeout, "udp.read_timeout": c.UDP.ReadTimeout,
	} {
		if d.Value() <= 0 || d.Value() > 24*time.Hour {
			return fmt.Errorf("%s must be positive and <=24h", name)
		}
	}
	if c.Upstream.Enabled {
		u, err := url.Parse(c.Upstream.URL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
			return fmt.Errorf("upstream.url must be an http(s) URL without userinfo")
		}
		if c.Upstream.Timeout.Value() <= 0 || c.Upstream.Timeout.Value() > time.Minute {
			return fmt.Errorf("upstream.timeout must be positive and <=1m")
		}
		if c.Upstream.InitialBackoff.Value() <= 0 || c.Upstream.MaxBackoff.Value() < c.Upstream.InitialBackoff.Value() || c.Upstream.MaxBackoff.Value() > 10*time.Minute {
			return fmt.Errorf("upstream backoff must be positive, initial <= max, and max <=10m")
		}
	}
	return nil
}

func validateAddress(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if host == "" {
		return fmt.Errorf("host must be explicit (use 127.0.0.1 for loopback)")
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 0 || p > 65535 {
		return fmt.Errorf("invalid port")
	}
	return nil
}
