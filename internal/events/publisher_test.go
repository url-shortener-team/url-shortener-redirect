package events

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/url-shortener-team/url-shortener-redirect/internal/config"
)

const testLinkID = "2f6b7c1e-3d4a-4f5b-8c9d-0e1f2a3b4c5d"

var uuidV7 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// syncBuffer is a goroutine-safe log sink.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// testBroker returns the config for RABBITMQ_TEST_URL
// (e.g. amqp://test:test@localhost:5672/). Without it the test is skipped;
// CI always sets it.
func testBroker(t *testing.T) (config.RabbitMQConfig, string) {
	t.Helper()
	raw := os.Getenv("RABBITMQ_TEST_URL")
	if raw == "" {
		t.Skip("RABBITMQ_TEST_URL is not set; skipping RabbitMQ tests")
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("RABBITMQ_TEST_URL: %v", err)
	}
	pass, _ := u.User.Password()
	vhost := strings.TrimPrefix(u.Path, "/")
	if vhost == "" {
		vhost = "/"
	}
	return config.RabbitMQConfig{
		Addr: u.Host, User: u.User.Username(), Password: config.Secret(pass),
		VHost: vhost, PublishTimeout: 2 * time.Second,
	}, raw
}

func startPublisher(t *testing.T, cfg config.RabbitMQConfig, opts ...Option) (*Publisher, *syncBuffer) {
	t.Helper()
	logs := &syncBuffer{}
	p := NewPublisher(cfg, slog.New(slog.NewJSONHandler(logs, nil)), opts...)
	t.Cleanup(func() { _ = p.Close() })
	waitReady(t, p, 10*time.Second)
	return p, logs
}

func waitReady(t *testing.T, p *Publisher, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for p.Ready() != nil {
		if time.Now().After(deadline) {
			t.Fatalf("publisher not ready after %v: %v", within, p.Ready())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// bindQueue declares an exclusive auto-delete queue bound like Link Service's
// queue and returns its deliveries.
func bindQueue(t *testing.T, rawURL string) <-chan amqp.Delivery {
	t.Helper()
	conn, err := amqp.Dial(rawURL)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	if err := ch.ExchangeDeclare(Exchange, ExchangeKind, true, false, false, false, nil); err != nil {
		t.Fatal(err)
	}
	q, err := ch.QueueDeclare("", false, true, true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ch.QueueBind(q.Name, RoutingKey, Exchange, false, nil); err != nil {
		t.Fatal(err)
	}
	deliveries, err := ch.Consume(q.Name, "", true, true, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	return deliveries
}

func receive(t *testing.T, deliveries <-chan amqp.Delivery) amqp.Delivery {
	t.Helper()
	select {
	case d := <-deliveries:
		return d
	case <-time.After(5 * time.Second):
		t.Fatal("no message received")
		return amqp.Delivery{}
	}
}

func TestNewUUIDv7(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 34, 56, 789_000_000, time.UTC)
	id := newUUIDv7(now)
	if !uuidV7.MatchString(id) {
		t.Fatalf("not a UUIDv7: %s", id)
	}
	// The first 48 bits are the Unix time in milliseconds.
	if got, want := strings.ReplaceAll(id[:13], "-", ""), "01a25ff31895"; got != want {
		t.Fatalf("timestamp bits %s, want %s", got, want)
	}
	if newUUIDv7(now) == id {
		t.Fatal("ids must be unique")
	}
	if later := newUUIDv7(now.Add(time.Millisecond)); later <= id {
		t.Fatalf("ids must be time-ordered: %s <= %s", later, id)
	}
}

func TestPublishWithoutConnection(t *testing.T) {
	// TEST-NET-1 is unroutable: the publisher keeps retrying in the background.
	p := NewPublisher(config.RabbitMQConfig{Addr: "192.0.2.1:5672", User: "u", Password: "p", VHost: "/", PublishTimeout: time.Second},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer func() { _ = p.Close() }()

	if !errors.Is(p.Ready(), ErrNotConnected) {
		t.Fatalf("Ready: %v", p.Ready())
	}
	start := time.Now()
	if _, err := p.Publish(context.Background(), Visit{LinkID: testLinkID, VisitedAt: time.Now()}); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Publish: %v", err)
	}
	if time.Since(start) > 50*time.Millisecond {
		t.Fatal("Publish must not wait for a connection")
	}
}

func TestCloseStopsReconnecting(t *testing.T) {
	p := NewPublisher(config.RabbitMQConfig{Addr: "127.0.0.1:1", User: "u", Password: "p", VHost: "/", PublishTimeout: time.Second},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestPublishDeliversContractMessage(t *testing.T) {
	cfg, raw := testBroker(t)
	deliveries := bindQueue(t, raw)
	p, _ := startPublisher(t, cfg)

	visitedAt := time.Date(2026, 12, 10, 9, 8, 7, 654_321_000, time.FixedZone("MSK", 3*3600))
	eventID, err := p.Publish(context.Background(), Visit{LinkID: testLinkID, VisitedAt: visitedAt, RequestID: "req-42"})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	d := receive(t, deliveries)

	var got map[string]any
	if err := json.Unmarshal(d.Body, &got); err != nil {
		t.Fatalf("body is not JSON: %s", d.Body)
	}
	want := map[string]any{
		"schema_version": float64(1),
		"event_id":       eventID,
		"link_id":        testLinkID,
		"visited_at":     "2026-12-10T06:08:07.654Z",
	}
	if len(got) != len(want) {
		t.Fatalf("body %v, want exactly %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("body[%s] = %v, want %v", k, got[k], v)
		}
	}
	if !uuidV7.MatchString(eventID) {
		t.Fatalf("event_id %q is not UUIDv7", eventID)
	}
	if d.ContentType != "application/json" || d.DeliveryMode != amqp.Persistent || d.MessageId != eventID {
		t.Fatalf("properties: content-type %q, delivery mode %d, message id %q", d.ContentType, d.DeliveryMode, d.MessageId)
	}
	if d.Exchange != Exchange || d.RoutingKey != RoutingKey || d.Headers["x-request-id"] != "req-42" {
		t.Fatalf("routing %s/%s, headers %v", d.Exchange, d.RoutingKey, d.Headers)
	}
	if !d.Timestamp.Equal(visitedAt.Truncate(time.Second)) {
		t.Fatalf("timestamp %v, want %v", d.Timestamp, visitedAt.Truncate(time.Second))
	}
}

func TestPublishConcurrent(t *testing.T) {
	cfg, raw := testBroker(t)
	deliveries := bindQueue(t, raw)
	p, _ := startPublisher(t, cfg)

	const n = 50
	var wg sync.WaitGroup
	ids := make(chan string, n)
	for range n {
		wg.Go(func() {
			id, err := p.Publish(context.Background(), Visit{LinkID: testLinkID, VisitedAt: time.Now()})
			if err != nil {
				t.Error(err)
				return
			}
			ids <- id
		})
	}
	wg.Wait()
	close(ids)

	sent := map[string]bool{}
	for id := range ids {
		sent[id] = true
	}
	for range n {
		d := receive(t, deliveries)
		if !sent[d.MessageId] {
			t.Fatalf("unexpected message %s", d.MessageId)
		}
		delete(sent, d.MessageId)
	}
	if len(sent) != 0 {
		t.Fatalf("%d events not delivered", len(sent))
	}
}

func TestReconnectAfterConnectionLoss(t *testing.T) {
	cfg, raw := testBroker(t)
	deliveries := bindQueue(t, raw)
	p, logs := startPublisher(t, cfg)

	p.mu.RLock()
	conn := p.conn
	p.mu.RUnlock()
	_ = conn.Close() // simulate a dropped connection

	// Wait for a new connection, not the old one before it is noticed.
	deadline := time.Now().Add(10 * time.Second)
	for {
		p.mu.RLock()
		reconnected := p.conn != nil && p.conn != conn
		p.mu.RUnlock()
		if reconnected && p.Ready() == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no reconnect: %v", p.Ready())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := p.Publish(context.Background(), Visit{LinkID: testLinkID, VisitedAt: time.Now()}); err != nil {
		t.Fatalf("Publish after reconnect: %v", err)
	}
	receive(t, deliveries)
	if !strings.Contains(logs.String(), "rabbitmq connection lost, reconnecting") {
		t.Fatalf("reconnect not logged: %s", logs.String())
	}
}

func TestUnroutableEventIsLogged(t *testing.T) {
	cfg, _ := testBroker(t)
	var hooked atomic.Int32
	p, logs := startPublisher(t, cfg, WithUnroutableHook(func() { hooked.Add(1) }))

	// No queue is bound in this test: the broker returns the message.
	eventID, err := p.Publish(context.Background(), Visit{LinkID: testLinkID, VisitedAt: time.Now()})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(logs.String(), eventID) {
		if time.Now().After(deadline) {
			t.Skipf("broker has a queue bound to %s (shared broker?); unroutable path not exercised", Exchange)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(logs.String(), "visit event unroutable") {
		t.Fatalf("logs: %s", logs.String())
	}
	if hooked.Load() != 1 {
		t.Fatalf("unroutable hook called %d times", hooked.Load())
	}
}

func TestPublishGuards(t *testing.T) {
	cfg, _ := testBroker(t)
	p, _ := startPublisher(t, cfg)
	visit := Visit{LinkID: testLinkID, VisitedAt: time.Now()}

	t.Run("blocked by broker", func(t *testing.T) {
		p.mu.Lock()
		p.blocked = true
		p.mu.Unlock()
		defer func() {
			p.mu.Lock()
			p.blocked = false
			p.mu.Unlock()
		}()
		if _, err := p.Publish(context.Background(), visit); !errors.Is(err, ErrBlocked) {
			t.Fatalf("got %v", err)
		}
		if !errors.Is(p.Ready(), ErrBlocked) {
			t.Fatalf("Ready: %v", p.Ready())
		}
	})
	t.Run("too many in flight", func(t *testing.T) {
		for range cap(p.inFlight) {
			p.inFlight <- struct{}{}
		}
		defer func() {
			for range cap(p.inFlight) {
				<-p.inFlight
			}
		}()
		if _, err := p.Publish(context.Background(), visit); !errors.Is(err, ErrBusy) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("caller context already done", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := p.Publish(ctx, visit); !errors.Is(err, ErrNotConfirmed) {
			t.Fatalf("got %v", err)
		}
	})
}
