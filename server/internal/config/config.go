package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	HardMaxChunkSize = 90 * 1024 * 1024 // Stay well under Cloudflare Free's 100 MB request body limit
	MinChunkSize     = 1 * 1024 * 1024  // 1 MiB minimum configured chunk size
)

type Config struct {
	ListenAddr       string
	AllowNonLoopback bool
	PublicBaseURL    string
	DBPath           string

	// AllowNonMountStorage is a test-only escape hatch. Production configs must
	// leave this false so mount registration requires a real Linux mount point.
	AllowNonMountStorage bool

	AccessTokenTTL   time.Duration
	RefreshTokenTTL  time.Duration
	QRTokenTTL       time.Duration
	UploadSessionTTL time.Duration
	CleanupInterval  time.Duration

	DefaultChunkSize int64
	MaxChunkSize     int64

	ArgonMemoryKiB uint32
	ArgonTime      uint32
	ArgonThreads   uint8

	ThumbWorkers    int
	MaxThumbDim     int
	InsecureCookies bool
}

func Default() Config {
	return Config{
		ListenAddr:       "127.0.0.1:8080",
		AllowNonLoopback: false,
		PublicBaseURL:    "",
		DBPath:           "./data/reelay.db",
		AccessTokenTTL:   15 * time.Minute,
		RefreshTokenTTL:  30 * 24 * time.Hour,
		QRTokenTTL:       10 * time.Minute,
		UploadSessionTTL: 24 * time.Hour,
		CleanupInterval:  15 * time.Minute,
		DefaultChunkSize: 16 * 1024 * 1024, // 16 MiB
		MaxChunkSize:     25 * 1024 * 1024, // 25 MiB
		ArgonMemoryKiB:   64 * 1024,        // 64 MiB (safe for Raspberry Pi)
		ArgonTime:        3,
		ArgonThreads:     2,
		ThumbWorkers:     2,
		MaxThumbDim:      512,
		InsecureCookies:  false,
	}
}

func LoadFromEnv() (Config, error) {
	cfg := Default()

	if v := env("REELAY_LISTEN_ADDR"); v != "" {
		cfg.ListenAddr = v
	}
	if v, ok, err := envBool("REELAY_ALLOW_NON_LOOPBACK"); err != nil {
		return cfg, err
	} else if ok {
		cfg.AllowNonLoopback = v
	}
	if v := env("REELAY_PUBLIC_BASE_URL"); v != "" {
		cfg.PublicBaseURL = strings.TrimRight(v, "/")
	}
	if v := env("REELAY_DB_PATH"); v != "" {
		cfg.DBPath = v
	}
	if v, ok, err := envDuration("REELAY_ACCESS_TOKEN_TTL"); err != nil {
		return cfg, err
	} else if ok {
		cfg.AccessTokenTTL = v
	}
	if v, ok, err := envDuration("REELAY_REFRESH_TOKEN_TTL"); err != nil {
		return cfg, err
	} else if ok {
		cfg.RefreshTokenTTL = v
	}
	if v, ok, err := envDuration("REELAY_QR_TOKEN_TTL"); err != nil {
		return cfg, err
	} else if ok {
		cfg.QRTokenTTL = v
	}
	if v, ok, err := envDuration("REELAY_UPLOAD_SESSION_TTL"); err != nil {
		return cfg, err
	} else if ok {
		cfg.UploadSessionTTL = v
	}
	if v, ok, err := envDuration("REELAY_CLEANUP_INTERVAL"); err != nil {
		return cfg, err
	} else if ok {
		cfg.CleanupInterval = v
	}
	if v, ok, err := envInt64("REELAY_DEFAULT_CHUNK_SIZE"); err != nil {
		return cfg, err
	} else if ok {
		cfg.DefaultChunkSize = v
	}
	if v, ok, err := envInt64("REELAY_MAX_CHUNK_SIZE"); err != nil {
		return cfg, err
	} else if ok {
		cfg.MaxChunkSize = v
	}
	if v, ok, err := envInt64("REELAY_ARGON_MEMORY_KIB"); err != nil {
		return cfg, err
	} else if ok {
		cfg.ArgonMemoryKiB = uint32(v)
	}
	if v, ok, err := envInt64("REELAY_ARGON_TIME"); err != nil {
		return cfg, err
	} else if ok {
		cfg.ArgonTime = uint32(v)
	}
	if v, ok, err := envInt64("REELAY_ARGON_THREADS"); err != nil {
		return cfg, err
	} else if ok {
		cfg.ArgonThreads = uint8(v)
	}
	if v, ok, err := envInt64("REELAY_THUMB_WORKERS"); err != nil {
		return cfg, err
	} else if ok {
		cfg.ThumbWorkers = int(v)
	}
	if v, ok, err := envInt64("REELAY_MAX_THUMB_DIM"); err != nil {
		return cfg, err
	} else if ok {
		cfg.MaxThumbDim = int(v)
	}
	if v, ok, err := envBool("REELAY_INSECURE_COOKIES"); err != nil {
		return cfg, err
	} else if ok {
		cfg.InsecureCookies = v
	}

	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func (c *Config) Validate() error {
	host, port, err := net.SplitHostPort(c.ListenAddr)
	if err != nil {
		return fmt.Errorf("invalid REELAY_LISTEN_ADDR %q: %w", c.ListenAddr, err)
	}
	if port == "" {
		return errors.New("REELAY_LISTEN_ADDR must include a port")
	}
	ip := net.ParseIP(host)
	isLoopback := (ip != nil && ip.IsLoopback()) || strings.EqualFold(host, "localhost")
	if !isLoopback && !c.AllowNonLoopback {
		return fmt.Errorf("refusing to bind to non-loopback address %q; bind to 127.0.0.1 for cloudflared or set --allow-non-loopback", c.ListenAddr)
	}

	if c.PublicBaseURL != "" {
		u, err := url.Parse(c.PublicBaseURL)
		if err != nil || u.Host == "" {
			return fmt.Errorf("invalid REELAY_PUBLIC_BASE_URL %q", c.PublicBaseURL)
		}
		if u.Scheme != "https" {
			uHost := u.Hostname()
			uIP := net.ParseIP(uHost)
			local := (uIP != nil && uIP.IsLoopback()) || strings.EqualFold(uHost, "localhost")
			if !(u.Scheme == "http" && local && c.InsecureCookies) {
				return fmt.Errorf("REELAY_PUBLIC_BASE_URL must use https:// (got %q)", c.PublicBaseURL)
			}
		}
		if u.RawQuery != "" || u.Fragment != "" {
			return errors.New("REELAY_PUBLIC_BASE_URL must not contain query or fragment")
		}
	}

	if c.DBPath == "" {
		return errors.New("DBPath cannot be empty")
	}

	if c.MaxChunkSize < MinChunkSize || c.MaxChunkSize > HardMaxChunkSize {
		return fmt.Errorf("MaxChunkSize must be between %d and %d bytes", MinChunkSize, HardMaxChunkSize)
	}
	if c.DefaultChunkSize < MinChunkSize || c.DefaultChunkSize > c.MaxChunkSize {
		return fmt.Errorf("DefaultChunkSize must be between %d and MaxChunkSize (%d)", MinChunkSize, c.MaxChunkSize)
	}
	if c.AccessTokenTTL < time.Minute || c.AccessTokenTTL > 24*time.Hour {
		return errors.New("AccessTokenTTL must be between 1m and 24h")
	}
	if c.RefreshTokenTTL < time.Hour || c.RefreshTokenTTL > 365*24*time.Hour {
		return errors.New("RefreshTokenTTL must be between 1h and 8760h")
	}
	if c.QRTokenTTL < time.Minute || c.QRTokenTTL > time.Hour {
		return errors.New("QRTokenTTL must be between 1m and 1h")
	}
	if c.ArgonMemoryKiB < 16*1024 || c.ArgonTime < 1 || c.ArgonThreads < 1 {
		return errors.New("Argon2id parameters too weak (need memory >= 16384 KiB, time >= 1, threads >= 1)")
	}
	if c.ThumbWorkers < 1 {
		c.ThumbWorkers = 1
	}
	if c.ThumbWorkers > 8 {
		c.ThumbWorkers = 8
	}
	if c.MaxThumbDim < 128 || c.MaxThumbDim > 2048 {
		return errors.New("MaxThumbDim must be between 128 and 2048")
	}
	return nil
}

func env(k string) string {
	return strings.TrimSpace(os.Getenv(k))
}

func envBool(k string) (bool, bool, error) {
	v := env(k)
	if v == "" {
		return false, false, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, false, fmt.Errorf("invalid bool for %s: %w", k, err)
	}
	return b, true, nil
}

func envInt64(k string) (int64, bool, error) {
	v := env(k)
	if v == "" {
		return 0, false, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, false, fmt.Errorf("invalid integer for %s: %w", k, err)
	}
	return n, true, nil
}

func envDuration(k string) (time.Duration, bool, error) {
	v := env(k)
	if v == "" {
		return 0, false, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, false, fmt.Errorf("invalid duration for %s: %w", k, err)
	}
	return d, true, nil
}
