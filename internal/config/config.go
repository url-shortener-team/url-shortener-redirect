// Package config loads service configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Config holds the service configuration.
type Config struct {
	// HTTPAddr is the listen address of the HTTP server, e.g. ":8080".
	HTTPAddr string
	// LogLevel is the minimum level of emitted log records.
	LogLevel slog.Level
	// ShutdownTimeout limits graceful shutdown of the HTTP server.
	ShutdownTimeout time.Duration
	// Link configures calls to Link Service.
	Link LinkConfig
	// Redis configures the store of unlock attempt counters.
	Redis RedisConfig
	// Unlock configures brute-force protection of password-protected links.
	Unlock UnlockConfig
	// RabbitMQ configures publishing of visit events.
	RabbitMQ RabbitMQConfig
	// TrustedProxies are networks whose X-Forwarded-For header is trusted
	// when determining the client IP.
	TrustedProxies []netip.Prefix
}

// RedisConfig configures the Redis client.
type RedisConfig struct {
	// Addr is host:port.
	Addr string
	// Password is optional.
	Password Secret
	// Timeout limits dial, read and write of a single operation.
	Timeout time.Duration
}

// RabbitMQConfig configures the connection used to publish visit events.
type RabbitMQConfig struct {
	// Addr is host:port.
	Addr string
	// User and Password authenticate the connection.
	User     string
	Password Secret
	// VHost is the virtual host, "/" by default.
	VHost string
	// PublishTimeout limits waiting for the broker confirmation of one event.
	PublishTimeout time.Duration
}

// UnlockConfig sets the limit of wrong passwords per short code and client IP:
// MaxAttempts failures within Window block further attempts for Block.
type UnlockConfig struct {
	MaxAttempts int
	Window      time.Duration
	Block       time.Duration
}

// LinkConfig configures the internal client of Link Service.
type LinkConfig struct {
	// BaseURL is the internal address of Link Service, without a trailing slash.
	BaseURL string
	// Token authenticates Redirect Service on internal endpoints.
	Token Secret
	// Timeout limits a single authorize call.
	Timeout time.Duration
}

// Secret holds a sensitive value. It never prints or logs its content.
type Secret string

// String implements fmt.Stringer without revealing the value.
func (Secret) String() string { return "[REDACTED]" }

// GoString implements fmt.GoStringer without revealing the value.
func (Secret) GoString() string { return "[REDACTED]" }

// LogValue implements slog.LogValuer without revealing the value.
func (Secret) LogValue() slog.Value { return slog.StringValue("[REDACTED]") }

// MarshalText implements encoding.TextMarshaler (used by JSON encoders)
// without revealing the value.
func (Secret) MarshalText() ([]byte, error) { return []byte("[REDACTED]"), nil }

// Reveal returns the actual value. Use only where the secret is sent.
func (s Secret) Reveal() string { return string(s) }

const (
	defaultHTTPAddr        = ":8080"
	defaultLogLevel        = "info"
	defaultShutdownTimeout = 10 * time.Second
	defaultLinkTimeout     = time.Second
	defaultRedisPort       = "6379"
	defaultRedisTimeout    = 200 * time.Millisecond
	defaultUnlockAttempts  = 5
	defaultUnlockWindow    = 15 * time.Minute
	defaultUnlockBlock     = 15 * time.Minute
	defaultRabbitPort      = "5672"
	defaultRabbitVHost     = "/"
	defaultPublishTimeout  = 500 * time.Millisecond
)

// Load reads the configuration using lookup, which has the semantics of
// os.LookupEnv. All invalid values are reported together.
func Load(lookup func(string) (string, bool)) (Config, error) {
	get := func(key, def string) string {
		if v, ok := lookup(key); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		return def
	}

	var (
		cfg  Config
		errs []error
	)

	cfg.HTTPAddr = get("HTTP_ADDR", defaultHTTPAddr)
	if err := validateAddr(cfg.HTTPAddr); err != nil {
		errs = append(errs, fmt.Errorf("HTTP_ADDR: %w", err))
	}

	level, err := parseLevel(get("LOG_LEVEL", defaultLogLevel))
	if err != nil {
		errs = append(errs, fmt.Errorf("LOG_LEVEL: %w", err))
	}
	cfg.LogLevel = level

	duration := func(key string, def time.Duration) time.Duration {
		raw := get(key, "")
		if raw == "" {
			return def
		}
		d, err := time.ParseDuration(raw)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: invalid duration %q", key, raw))
		case d <= 0:
			errs = append(errs, fmt.Errorf("%s: must be positive, got %q", key, raw))
		default:
			return d
		}
		return def
	}

	cfg.ShutdownTimeout = duration("SHUTDOWN_TIMEOUT", defaultShutdownTimeout)

	cfg.Link.BaseURL = strings.TrimRight(get("LINK_SERVICE_URL", ""), "/")
	if err := validateBaseURL(cfg.Link.BaseURL); err != nil {
		errs = append(errs, fmt.Errorf("LINK_SERVICE_URL: %w", err))
	}
	cfg.Link.Token = Secret(get("INTERNAL_SERVICE_TOKEN", ""))
	if cfg.Link.Token == "" {
		errs = append(errs, errors.New("INTERNAL_SERVICE_TOKEN: required"))
	}
	cfg.Link.Timeout = duration("LINK_SERVICE_TIMEOUT", defaultLinkTimeout)

	redisHost := get("REDIS_HOST", "")
	if redisHost == "" {
		errs = append(errs, errors.New("REDIS_HOST: required"))
	}
	cfg.Redis.Addr = net.JoinHostPort(redisHost, get("REDIS_PORT", defaultRedisPort))
	if redisHost != "" {
		if err := validateAddr(cfg.Redis.Addr); err != nil {
			errs = append(errs, fmt.Errorf("REDIS_PORT: %w", err))
		}
	}
	cfg.Redis.Password = Secret(get("REDIS_PASSWORD", ""))
	cfg.Redis.Timeout = duration("REDIS_TIMEOUT", defaultRedisTimeout)

	cfg.Unlock.MaxAttempts = defaultUnlockAttempts
	if raw := get("UNLOCK_MAX_ATTEMPTS", ""); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			errs = append(errs, fmt.Errorf("UNLOCK_MAX_ATTEMPTS: must be a positive integer, got %q", raw))
		} else {
			cfg.Unlock.MaxAttempts = n
		}
	}
	cfg.Unlock.Window = duration("UNLOCK_WINDOW", defaultUnlockWindow)
	cfg.Unlock.Block = duration("UNLOCK_BLOCK", defaultUnlockBlock)

	rabbitHost := get("RABBITMQ_HOST", "")
	if rabbitHost == "" {
		errs = append(errs, errors.New("RABBITMQ_HOST: required"))
	}
	cfg.RabbitMQ.Addr = net.JoinHostPort(rabbitHost, get("RABBITMQ_PORT", defaultRabbitPort))
	if rabbitHost != "" {
		if err := validateAddr(cfg.RabbitMQ.Addr); err != nil {
			errs = append(errs, fmt.Errorf("RABBITMQ_PORT: %w", err))
		}
	}
	cfg.RabbitMQ.User = get("RABBITMQ_USER", "")
	if cfg.RabbitMQ.User == "" {
		errs = append(errs, errors.New("RABBITMQ_USER: required"))
	}
	cfg.RabbitMQ.Password = Secret(get("RABBITMQ_PASSWORD", ""))
	if cfg.RabbitMQ.Password == "" {
		errs = append(errs, errors.New("RABBITMQ_PASSWORD: required"))
	}
	cfg.RabbitMQ.VHost = get("RABBITMQ_VHOST", defaultRabbitVHost)
	cfg.RabbitMQ.PublishTimeout = duration("RABBITMQ_PUBLISH_TIMEOUT", defaultPublishTimeout)

	proxies, err := parsePrefixes(get("TRUSTED_PROXIES", ""))
	if err != nil {
		errs = append(errs, fmt.Errorf("TRUSTED_PROXIES: %w", err))
	}
	cfg.TrustedProxies = proxies

	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}
	return cfg, nil
}

func validateAddr(addr string) error {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid address %q: expected host:port or :port", addr)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("invalid port %q", port)
	}
	return nil
}

// parsePrefixes parses a comma-separated list of CIDRs or single IPs.
func parsePrefixes(raw string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for item := range strings.SplitSeq(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if p, err := netip.ParsePrefix(item); err == nil {
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(item)
		if err != nil {
			return nil, fmt.Errorf("invalid CIDR or IP %q", item)
		}
		a = a.Unmap()
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	return out, nil
}

func validateBaseURL(raw string) error {
	if raw == "" {
		return errors.New("required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("invalid URL")
	}
	if u.User != nil {
		// Do not echo the value: it contains credentials.
		return errors.New("credentials in URL are not allowed")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid URL %q: expected http(s)://host[:port][/path]", raw)
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return fmt.Errorf("invalid URL %q: query and fragment are not allowed", raw)
	}
	return nil
}

func parseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("unknown level %q: use debug, info, warn or error", s)
	}
}
