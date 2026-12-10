package ratelimit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/url-shortener-team/url-shortener-redirect/internal/config"
)

// newTestLimiter connects to the Redis given by REDIS_TEST_ADDR
// (e.g. localhost:6379). Without it the tests are skipped; CI always sets it.
func newTestLimiter(t *testing.T, opts config.UnlockConfig) (*Limiter, *redis.Client) {
	t.Helper()
	addr := os.Getenv("REDIS_TEST_ADDR")
	if addr == "" {
		t.Skip("REDIS_TEST_ADDR is not set; skipping Redis tests")
	}
	rdb := NewRedisClient(config.RedisConfig{Addr: addr, Timeout: time.Second}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { _ = rdb.Close() })
	l := New(rdb, opts)
	if err := l.Ping(context.Background()); err != nil {
		t.Fatalf("Redis at %s is not reachable: %v", addr, err)
	}
	return l, rdb
}

func uniqueKey(t *testing.T) string {
	t.Helper()
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "Abc123|203.0.113." + hex.EncodeToString(b)
}

func TestBlockAfterMaxAttempts(t *testing.T) {
	l, _ := newTestLimiter(t, config.UnlockConfig{MaxAttempts: 3, Window: time.Minute, Block: 2 * time.Minute})
	ctx := context.Background()
	key := uniqueKey(t)

	for i := 1; i <= 2; i++ {
		d, err := l.Fail(ctx, key)
		if err != nil || d != 0 {
			t.Fatalf("attempt %d: block %v, err %v", i, d, err)
		}
		if d, err := l.Blocked(ctx, key); err != nil || d != 0 {
			t.Fatalf("attempt %d: blocked early: %v %v", i, d, err)
		}
	}
	d, err := l.Fail(ctx, key)
	if err != nil || d != 2*time.Minute {
		t.Fatalf("third failure: block %v, err %v", d, err)
	}
	left, err := l.Blocked(ctx, key)
	if err != nil || left <= time.Minute || left > 2*time.Minute {
		t.Fatalf("blocked for %v, err %v", left, err)
	}
	if d, _ := l.Blocked(ctx, uniqueKey(t)); d != 0 {
		t.Fatal("other keys must not be blocked")
	}
}

func TestResetClearsCounter(t *testing.T) {
	l, _ := newTestLimiter(t, config.UnlockConfig{MaxAttempts: 2, Window: time.Minute, Block: time.Minute})
	ctx := context.Background()
	key := uniqueKey(t)

	if _, err := l.Fail(ctx, key); err != nil {
		t.Fatal(err)
	}
	if err := l.Reset(ctx, key); err != nil {
		t.Fatal(err)
	}
	if d, err := l.Fail(ctx, key); err != nil || d != 0 {
		t.Fatalf("counter not reset: block %v, err %v", d, err)
	}
}

func TestWindowExpires(t *testing.T) {
	l, _ := newTestLimiter(t, config.UnlockConfig{MaxAttempts: 2, Window: 100 * time.Millisecond, Block: time.Minute})
	ctx := context.Background()
	key := uniqueKey(t)

	if _, err := l.Fail(ctx, key); err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
	if d, err := l.Fail(ctx, key); err != nil || d != 0 {
		t.Fatalf("old failure still counted: block %v, err %v", d, err)
	}
}

func TestBlockExpires(t *testing.T) {
	l, _ := newTestLimiter(t, config.UnlockConfig{MaxAttempts: 1, Window: time.Minute, Block: 100 * time.Millisecond})
	ctx := context.Background()
	key := uniqueKey(t)

	if d, err := l.Fail(ctx, key); err != nil || d == 0 {
		t.Fatalf("expected block, got %v %v", d, err)
	}
	time.Sleep(250 * time.Millisecond)
	if d, err := l.Blocked(ctx, key); err != nil || d != 0 {
		t.Fatalf("block did not expire: %v %v", d, err)
	}
}

func TestConcurrentFailuresBlockExactlyOnce(t *testing.T) {
	const attempts = 5
	l, _ := newTestLimiter(t, config.UnlockConfig{MaxAttempts: attempts, Window: time.Minute, Block: time.Minute})
	ctx := context.Background()
	key := uniqueKey(t)

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		blocked int
	)
	for range attempts {
		wg.Go(func() {
			d, err := l.Fail(ctx, key)
			if err != nil {
				t.Error(err)
				return
			}
			if d > 0 {
				mu.Lock()
				blocked++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if blocked != 1 {
		t.Fatalf("exactly one of %d concurrent failures must trigger the block, got %d", attempts, blocked)
	}
}

func TestKeysAreHashed(t *testing.T) {
	l, rdb := newTestLimiter(t, config.UnlockConfig{MaxAttempts: 5, Window: time.Minute, Block: time.Minute})
	ctx := context.Background()
	key := "PlainCode42|198.51.100.77"
	if _, err := l.Fail(ctx, key); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Reset(ctx, key) })

	fail, _ := keys(key)
	if n, err := rdb.Exists(ctx, fail).Result(); err != nil || n != 1 {
		t.Fatalf("counter key missing: %v %v", n, err)
	}
	for _, s := range []string{"PlainCode42", "198.51.100.77"} {
		if strings.Contains(fail, s) {
			t.Fatalf("key %q contains %q in clear", fail, s)
		}
	}
}

func TestUnavailableRedisFailsFast(t *testing.T) {
	// Unroutable address (TEST-NET-1): errors must come back within the timeout.
	rdb := NewRedisClient(config.RedisConfig{Addr: "192.0.2.1:6379", Timeout: 100 * time.Millisecond}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { _ = rdb.Close() })
	l := New(rdb, config.UnlockConfig{MaxAttempts: 5, Window: time.Minute, Block: time.Minute})

	start := time.Now()
	if _, err := l.Blocked(context.Background(), "k"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := l.Fail(context.Background(), "k"); err == nil {
		t.Fatal("expected error")
	}
	if err := l.Reset(context.Background(), "k"); err == nil {
		t.Fatal("expected error")
	}
	// Three operations, one dial attempt each, 100ms timeout.
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("calls to an unavailable Redis took %v", elapsed)
	}
}
