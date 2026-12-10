package config

import (
	"bytes"
	"fmt"
	"log/slog"
	"maps"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"
)

// required holds the variables without defaults.
var required = map[string]string{
	"LINK_SERVICE_URL":       "http://link-service:8000",
	"INTERNAL_SERVICE_TOKEN": "s3cr3t-token",
	"REDIS_HOST":             "redis",
	"RABBITMQ_HOST":          "rabbitmq",
	"RABBITMQ_USER":          "app",
	"RABBITMQ_PASSWORD":      "rabbit-pass",
}

func env(overrides map[string]string) func(string) (string, bool) {
	m := make(map[string]string, len(required)+len(overrides))
	maps.Copy(m, required)
	maps.Copy(m, overrides)
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Config{
		HTTPAddr:        ":8080",
		LogLevel:        slog.LevelInfo,
		ShutdownTimeout: 10 * time.Second,
		Link: LinkConfig{
			BaseURL: "http://link-service:8000",
			Token:   "s3cr3t-token",
			Timeout: time.Second,
		},
		Redis:  RedisConfig{Addr: "redis:6379", Timeout: 200 * time.Millisecond},
		Unlock: UnlockConfig{MaxAttempts: 5, Window: 15 * time.Minute, Block: 15 * time.Minute},
		RabbitMQ: RabbitMQConfig{
			Addr: "rabbitmq:5672", User: "app", Password: "rabbit-pass",
			VHost: "/", PublishTimeout: 500 * time.Millisecond,
		},
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Fatalf("got %+v, want %+v", cfg, want)
	}
}

func TestLoadCustomValues(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		"HTTP_ADDR":            "127.0.0.1:9090",
		"LOG_LEVEL":            " DEBUG ",
		"SHUTDOWN_TIMEOUT":     "3s",
		"LINK_SERVICE_URL":     "https://link.internal/base/",
		"LINK_SERVICE_TIMEOUT": "250ms",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.HTTPAddr != "127.0.0.1:9090" || cfg.LogLevel != slog.LevelDebug || cfg.ShutdownTimeout != 3*time.Second {
		t.Fatalf("unexpected server config: %+v", cfg)
	}
	if cfg.Link.BaseURL != "https://link.internal/base" || cfg.Link.Timeout != 250*time.Millisecond {
		t.Fatalf("unexpected link config: %+v", cfg.Link)
	}
}

func TestLoadBlankUsesDefault(t *testing.T) {
	cfg, err := Load(env(map[string]string{"HTTP_ADDR": "  ", "LOG_LEVEL": "", "LINK_SERVICE_TIMEOUT": " "}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.HTTPAddr != ":8080" || cfg.LogLevel != slog.LevelInfo || cfg.Link.Timeout != time.Second {
		t.Fatalf("defaults not applied: %+v", cfg)
	}
}

func TestLoadInvalidValues(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr []string
	}{
		{"addr without port", map[string]string{"HTTP_ADDR": "localhost"}, []string{"HTTP_ADDR"}},
		{"port out of range", map[string]string{"HTTP_ADDR": ":70000"}, []string{"HTTP_ADDR"}},
		{"port zero", map[string]string{"HTTP_ADDR": ":0"}, []string{"HTTP_ADDR"}},
		{"unknown level", map[string]string{"LOG_LEVEL": "verbose"}, []string{"LOG_LEVEL"}},
		{"bad duration", map[string]string{"SHUTDOWN_TIMEOUT": "ten"}, []string{"SHUTDOWN_TIMEOUT"}},
		{"negative duration", map[string]string{"SHUTDOWN_TIMEOUT": "-1s"}, []string{"SHUTDOWN_TIMEOUT"}},
		{"link url missing", map[string]string{"LINK_SERVICE_URL": ""}, []string{"LINK_SERVICE_URL: required"}},
		{"link url not http", map[string]string{"LINK_SERVICE_URL": "ftp://link"}, []string{"LINK_SERVICE_URL"}},
		{"link url relative", map[string]string{"LINK_SERVICE_URL": "link-service:8000"}, []string{"LINK_SERVICE_URL"}},
		{"link url with query", map[string]string{"LINK_SERVICE_URL": "http://link?x=1"}, []string{"LINK_SERVICE_URL"}},
		{"link url with fragment", map[string]string{"LINK_SERVICE_URL": "http://link#x"}, []string{"LINK_SERVICE_URL"}},
		{"token missing", map[string]string{"INTERNAL_SERVICE_TOKEN": " "}, []string{"INTERNAL_SERVICE_TOKEN: required"}},
		{"link timeout zero", map[string]string{"LINK_SERVICE_TIMEOUT": "0s"}, []string{"LINK_SERVICE_TIMEOUT"}},
		{"redis host missing", map[string]string{"REDIS_HOST": ""}, []string{"REDIS_HOST: required"}},
		{"redis port invalid", map[string]string{"REDIS_PORT": "abc"}, []string{"REDIS_PORT"}},
		{"redis timeout invalid", map[string]string{"REDIS_TIMEOUT": "fast"}, []string{"REDIS_TIMEOUT"}},
		{"attempts zero", map[string]string{"UNLOCK_MAX_ATTEMPTS": "0"}, []string{"UNLOCK_MAX_ATTEMPTS"}},
		{"attempts not a number", map[string]string{"UNLOCK_MAX_ATTEMPTS": "five"}, []string{"UNLOCK_MAX_ATTEMPTS"}},
		{"window invalid", map[string]string{"UNLOCK_WINDOW": "-1m"}, []string{"UNLOCK_WINDOW"}},
		{"block invalid", map[string]string{"UNLOCK_BLOCK": "x"}, []string{"UNLOCK_BLOCK"}},
		{"rabbit host missing", map[string]string{"RABBITMQ_HOST": ""}, []string{"RABBITMQ_HOST: required"}},
		{"rabbit port invalid", map[string]string{"RABBITMQ_PORT": "0"}, []string{"RABBITMQ_PORT"}},
		{"rabbit user missing", map[string]string{"RABBITMQ_USER": ""}, []string{"RABBITMQ_USER: required"}},
		{"rabbit password missing", map[string]string{"RABBITMQ_PASSWORD": ""}, []string{"RABBITMQ_PASSWORD: required"}},
		{"publish timeout invalid", map[string]string{"RABBITMQ_PUBLISH_TIMEOUT": "-5ms"}, []string{"RABBITMQ_PUBLISH_TIMEOUT"}},
		{"bad proxy", map[string]string{"TRUSTED_PROXIES": "10.0.0.0/8, nope"}, []string{"TRUSTED_PROXIES", "nope"}},
		{
			"all errors reported",
			map[string]string{"HTTP_ADDR": "x", "LOG_LEVEL": "x", "SHUTDOWN_TIMEOUT": "x", "LINK_SERVICE_URL": "x", "INTERNAL_SERVICE_TOKEN": "", "LINK_SERVICE_TIMEOUT": "x"},
			[]string{"HTTP_ADDR", "LOG_LEVEL", "SHUTDOWN_TIMEOUT", "LINK_SERVICE_URL", "INTERNAL_SERVICE_TOKEN", "LINK_SERVICE_TIMEOUT"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(env(tt.env))
			if err == nil {
				t.Fatal("expected error")
			}
			for _, s := range tt.wantErr {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("error %q does not mention %s", err, s)
				}
			}
		})
	}
}

func TestLoadDoesNotEchoURLCredentials(t *testing.T) {
	_, err := Load(env(map[string]string{"LINK_SERVICE_URL": "http://user:hunter2@link"}))
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("credentials leaked into error: %v", err)
	}
}

func TestSecretIsNeverPrinted(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("cfg", slog.Any("token", cfg.Link.Token), slog.Any("cfg", cfg))
	outputs := []string{
		fmt.Sprint(cfg.Link.Token),
		fmt.Sprintf("%v %+v %#v %s", cfg, cfg, cfg, cfg.Link.Token),
		buf.String(),
	}
	for _, out := range outputs {
		if strings.Contains(out, "s3cr3t-token") {
			t.Fatalf("secret leaked: %s", out)
		}
	}
	if cfg.Link.Token.Reveal() != "s3cr3t-token" {
		t.Fatal("Reveal must return the value")
	}
}

func TestLoadRedisUnlockAndProxies(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		"REDIS_HOST":          "cache.internal",
		"REDIS_PORT":          "6380",
		"REDIS_PASSWORD":      "redis-pass",
		"REDIS_TIMEOUT":       "50ms",
		"UNLOCK_MAX_ATTEMPTS": "3",
		"UNLOCK_WINDOW":       "1m",
		"UNLOCK_BLOCK":        "2m",
		"TRUSTED_PROXIES":     " 10.0.0.0/8 , 172.18.0.5, ::1 ,192.168.1.77/24",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Redis != (RedisConfig{Addr: "cache.internal:6380", Password: "redis-pass", Timeout: 50 * time.Millisecond}) {
		t.Fatalf("redis: %+v", cfg.Redis)
	}
	if cfg.Unlock != (UnlockConfig{MaxAttempts: 3, Window: time.Minute, Block: 2 * time.Minute}) {
		t.Fatalf("unlock: %+v", cfg.Unlock)
	}
	want := []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.18.0.5/32"),
		netip.MustParsePrefix("::1/128"),
		netip.MustParsePrefix("192.168.1.0/24"),
	}
	if !reflect.DeepEqual(cfg.TrustedProxies, want) {
		t.Fatalf("proxies: %v", cfg.TrustedProxies)
	}
	if strings.Contains(fmt.Sprintf("%+v", cfg), "redis-pass") {
		t.Fatal("redis password leaked")
	}
}

func TestLoadRabbitMQ(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		"RABBITMQ_HOST":            "mq.internal",
		"RABBITMQ_PORT":            "5673",
		"RABBITMQ_VHOST":           "shortener",
		"RABBITMQ_PUBLISH_TIMEOUT": "250ms",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := RabbitMQConfig{Addr: "mq.internal:5673", User: "app", Password: "rabbit-pass", VHost: "shortener", PublishTimeout: 250 * time.Millisecond}
	if cfg.RabbitMQ != want {
		t.Fatalf("got %+v, want %+v", cfg.RabbitMQ, want)
	}
	if strings.Contains(fmt.Sprintf("%+v %#v", cfg, cfg), "rabbit-pass") {
		t.Fatal("rabbitmq password leaked")
	}
}
