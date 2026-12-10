// Package ratelimit limits wrong password attempts on protected links.
//
// After MaxAttempts failures for the same key within Window, the key is
// blocked for Block. Counters live in Redis, so the service stays stateless.
// Keys are hashed: Redis never stores short codes or client IPs in clear.
package ratelimit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/url-shortener-team/url-shortener-redirect/internal/config"
)

const keyPrefix = "redirect:unlock:"

// failScript atomically counts a failure and, when the limit is reached,
// sets the block key and clears the counter. It returns the block duration
// in milliseconds, or 0 if the key is not blocked yet.
//
// KEYS[1] - failure counter, KEYS[2] - block flag.
// ARGV[1] - window ms, ARGV[2] - max attempts, ARGV[3] - block ms.
var failScript = redis.NewScript(`
local n = redis.call('INCR', KEYS[1])
if n == 1 then
  redis.call('PEXPIRE', KEYS[1], ARGV[1])
end
if n >= tonumber(ARGV[2]) then
  redis.call('SET', KEYS[2], '1', 'PX', ARGV[3])
  redis.call('DEL', KEYS[1])
  return tonumber(ARGV[3])
end
return 0
`)

// Limiter counts wrong password attempts in Redis. It is safe for concurrent use.
type Limiter struct {
	rdb  redis.UniversalClient
	opts config.UnlockConfig
}

// New returns a limiter using rdb.
func New(rdb redis.UniversalClient, opts config.UnlockConfig) *Limiter {
	return &Limiter{rdb: rdb, opts: opts}
}

// NewRedisClient builds a Redis client that fails fast: one attempt per
// operation, bounded by cfg.Timeout. Library logs go to logger.
func NewRedisClient(cfg config.RedisConfig, logger *slog.Logger) *redis.Client {
	redis.SetLogger(slogAdapter{logger: logger})
	return redis.NewClient(&redis.Options{
		Addr:         cfg.Addr,
		Password:     cfg.Password.Reveal(),
		DialTimeout:  cfg.Timeout,
		ReadTimeout:  cfg.Timeout,
		WriteTimeout: cfg.Timeout,
		PoolTimeout:  cfg.Timeout,
		// No retries: a slow or absent Redis must not delay visitors.
		// MaxRetries covers commands, DialerRetries covers connecting
		// (go-redis defaults to 5 dial attempts with backoff).
		MaxRetries:    -1,
		DialerRetries: 1,
	})
}

// keys returns the counter and block keys for a raw key. The hash tag {…}
// keeps both keys in one slot, as required for scripts on Redis Cluster.
func keys(raw string) (fail, block string) {
	sum := sha256.Sum256([]byte(raw))
	h := hex.EncodeToString(sum[:16])
	return keyPrefix + "{" + h + "}:fail", keyPrefix + "{" + h + "}:block"
}

// Blocked returns the remaining block time for key, or 0 if not blocked.
func (l *Limiter) Blocked(ctx context.Context, key string) (time.Duration, error) {
	_, block := keys(key)
	ttl, err := l.rdb.PTTL(ctx, block).Result()
	if err != nil {
		return 0, fmt.Errorf("redis pttl: %w", err)
	}
	// PTTL returns -2 for a missing key and -1 for a key without expiry.
	if ttl <= 0 {
		return 0, nil
	}
	return ttl, nil
}

// Fail records a wrong password for key. It returns the block duration if
// this failure reached the limit, or 0 otherwise.
func (l *Limiter) Fail(ctx context.Context, key string) (time.Duration, error) {
	fail, block := keys(key)
	ms, err := failScript.Run(ctx, l.rdb, []string{fail, block},
		l.opts.Window.Milliseconds(), l.opts.MaxAttempts, l.opts.Block.Milliseconds()).Int64()
	if err != nil {
		return 0, fmt.Errorf("redis fail script: %w", err)
	}
	return time.Duration(ms) * time.Millisecond, nil
}

// Reset clears the failure counter for key after a correct password.
func (l *Limiter) Reset(ctx context.Context, key string) error {
	fail, _ := keys(key)
	if err := l.rdb.Del(ctx, fail).Err(); err != nil {
		return fmt.Errorf("redis del: %w", err)
	}
	return nil
}

// Ping checks that Redis answers.
func (l *Limiter) Ping(ctx context.Context) error {
	if err := l.rdb.Ping(ctx).Err(); err != nil {
		return fmt.Errorf("redis ping: %w", err)
	}
	return nil
}

// slogAdapter routes go-redis internal logs into the service JSON logger.
type slogAdapter struct{ logger *slog.Logger }

func (a slogAdapter) Printf(ctx context.Context, format string, v ...any) {
	a.logger.WarnContext(ctx, "redis client", slog.String("detail", fmt.Sprintf(format, v...)))
}
