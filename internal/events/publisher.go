package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/url-shortener-team/url-shortener-redirect/internal/config"
)

// Errors returned by Publish. The visit is lost in all cases: delivery is
// best effort by design (spec 7.2, no outbox).
var (
	// ErrNotConnected: there is no connection to the broker right now.
	ErrNotConnected = errors.New("rabbitmq not connected")
	// ErrBlocked: the broker asked publishers to pause (resource alarm).
	ErrBlocked = errors.New("rabbitmq connection blocked by broker")
	// ErrBusy: too many publishes are already waiting for the broker.
	ErrBusy = errors.New("too many publishes in flight")
	// ErrNotConfirmed: the broker did not confirm in time or rejected (nack).
	ErrNotConfirmed = errors.New("rabbitmq did not confirm the event")
)

const (
	dialTimeout   = 5 * time.Second
	heartbeat     = 10 * time.Second
	minBackoff    = 500 * time.Millisecond
	maxBackoff    = 30 * time.Second
	maxInFlight   = 256
	closeDeadline = 5 * time.Second
)

// Publisher keeps one connection and one confirm-mode channel to RabbitMQ,
// reconnecting in the background. Publish never waits for a connection.
// It is safe for concurrent use.
type Publisher struct {
	cfg    config.RabbitMQConfig
	logger *slog.Logger

	mu      sync.RWMutex
	conn    *amqp.Connection
	ch      *amqp.Channel
	blocked bool

	onUnroutable func()

	inFlight chan struct{}
	stopCtx  context.Context // cancelled by Close; aborts a dial in progress
	stopFn   context.CancelFunc
	stopped  chan struct{}
}

// Option configures a Publisher.
type Option func(*Publisher)

// WithUnroutableHook calls f for every event the broker returns because no
// queue is bound (e.g. to count it in metrics).
func WithUnroutableHook(f func()) Option {
	return func(p *Publisher) { p.onUnroutable = f }
}

// NewPublisher starts connecting in the background and returns immediately.
func NewPublisher(cfg config.RabbitMQConfig, logger *slog.Logger, opts ...Option) *Publisher {
	stopCtx, stopFn := context.WithCancel(context.Background())
	p := &Publisher{
		cfg:      cfg,
		logger:   logger,
		inFlight: make(chan struct{}, maxInFlight),
		stopCtx:  stopCtx,
		stopFn:   stopFn,
		stopped:  make(chan struct{}),
	}
	for _, o := range opts {
		o(p)
	}
	go p.run()
	return p
}

// Ready returns nil when events can be published right now.
func (p *Publisher) Ready() error {
	p.mu.RLock()
	defer p.mu.RUnlock()
	switch {
	case p.ch == nil || p.ch.IsClosed():
		return ErrNotConnected
	case p.blocked:
		return ErrBlocked
	default:
		return nil
	}
}

// Publish sends a visit event and waits for the broker confirmation at most
// PublishTimeout (or until ctx is done). The socket write of the AMQP library
// is not context-aware, so it runs in its own goroutine; maxInFlight bounds
// how many such goroutines may wait on a stuck broker.
func (p *Publisher) Publish(ctx context.Context, v Visit) (eventID string, err error) {
	ctx, cancel := context.WithTimeout(ctx, p.cfg.PublishTimeout)
	defer cancel()

	p.mu.RLock()
	ch, blocked := p.ch, p.blocked
	p.mu.RUnlock()
	if ch == nil || ch.IsClosed() {
		return "", ErrNotConnected
	}
	if blocked {
		return "", ErrBlocked
	}

	select {
	case p.inFlight <- struct{}{}:
	default:
		return "", ErrBusy
	}

	now := time.Now()
	eventID = newUUIDv7(now)
	visitedAt := v.VisitedAt.UTC()
	payload, err := json.Marshal(body{
		SchemaVersion: SchemaVersion,
		EventID:       eventID,
		LinkID:        v.LinkID,
		VisitedAt:     visitedAt.Format(visitedAtLayout),
	})
	if err != nil {
		<-p.inFlight
		return "", fmt.Errorf("encode event: %w", err)
	}
	msg := amqp.Publishing{
		ContentType:  "application/json",
		DeliveryMode: amqp.Persistent,
		MessageId:    eventID,
		Timestamp:    visitedAt,
		Body:         payload,
	}
	if v.RequestID != "" {
		msg.Headers = amqp.Table{"x-request-id": v.RequestID}
	}

	done := make(chan error, 1)
	go func() {
		defer func() { <-p.inFlight }()
		// mandatory=true: if no queue is bound the broker returns the message
		// and the return is logged, instead of dropping it silently.
		dc, err := ch.PublishWithDeferredConfirm(Exchange, RoutingKey, true, false, msg)
		if err != nil {
			done <- fmt.Errorf("%w: %w", ErrNotConnected, err)
			return
		}
		if dc == nil { // only without confirm mode, which connect always enables
			done <- fmt.Errorf("%w: channel not in confirm mode", ErrNotConfirmed)
			return
		}
		// Waits until ack/nack; a closing channel resolves it as nack.
		<-dc.Done()
		if !dc.Acked() {
			done <- fmt.Errorf("%w: nack", ErrNotConfirmed)
			return
		}
		done <- nil
	}()

	select {
	case err := <-done:
		return eventID, err
	case <-ctx.Done():
		return eventID, fmt.Errorf("%w: %w", ErrNotConfirmed, ctx.Err())
	}
}

// Close stops reconnecting and closes the connection. It waits at most
// closeDeadline for the background loop.
func (p *Publisher) Close() error {
	p.stopFn()
	select {
	case <-p.stopped:
	case <-time.After(closeDeadline):
		return errors.New("rabbitmq publisher did not stop in time")
	}
	return nil
}

// run connects, waits for the connection to close and reconnects with
// exponential backoff until Close is called.
func (p *Publisher) run() {
	defer close(p.stopped)
	backoff := minBackoff
	for {
		conn, closed, err := p.connect()
		if err != nil {
			p.logger.Warn("rabbitmq connect failed, visit events are lost until it recovers",
				slog.String("rabbitmq_addr", p.cfg.Addr),
				slog.String("retry_in", backoff.String()),
				slog.String("error", err.Error()))
			select {
			case <-p.stopCtx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, maxBackoff)
			continue
		}
		backoff = minBackoff
		p.logger.Info("rabbitmq connected", slog.String("rabbitmq_addr", p.cfg.Addr))

		select {
		case <-p.stopCtx.Done():
			p.setChannel(nil, nil)
			_ = conn.Close()
			return
		case amqpErr := <-closed:
			p.setChannel(nil, nil)
			attrs := []any{slog.String("rabbitmq_addr", p.cfg.Addr)}
			if amqpErr != nil {
				attrs = append(attrs, slog.String("error", amqpErr.Error()))
			}
			p.logger.Warn("rabbitmq connection lost, reconnecting", attrs...)
		}
	}
}

// connect dials, opens a confirm-mode channel and declares the exchange.
// It returns a channel that delivers when the connection or channel closes.
func (p *Publisher) connect() (*amqp.Connection, <-chan *amqp.Error, error) {
	conn, err := amqp.DialConfig("amqp://"+p.cfg.Addr+"/", amqp.Config{
		SASL:      []amqp.Authentication{&amqp.PlainAuth{Username: p.cfg.User, Password: p.cfg.Password.Reveal()}},
		Vhost:     p.cfg.VHost,
		Heartbeat: heartbeat,
		Dial:      p.dial,
		Properties: amqp.Table{
			"connection_name": "redirect-service",
		},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("dial: %w", err)
	}
	fail := func(step string, err error) (*amqp.Connection, <-chan *amqp.Error, error) {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("%s: %w", step, err)
	}

	ch, err := conn.Channel()
	if err != nil {
		return fail("open channel", err)
	}
	if err := ch.Confirm(false); err != nil {
		return fail("enable confirms", err)
	}
	if err := ch.ExchangeDeclare(Exchange, ExchangeKind, true, false, false, false, nil); err != nil {
		return fail("declare exchange", err)
	}

	// Either the connection or the channel closing means reconnect.
	closed := make(chan *amqp.Error, 1)
	connClosed := conn.NotifyClose(make(chan *amqp.Error, 1))
	chClosed := ch.NotifyClose(make(chan *amqp.Error, 1))
	go func() {
		select {
		case err := <-connClosed:
			closed <- err
		case err := <-chClosed:
			closed <- err
		}
	}()

	returns := ch.NotifyReturn(make(chan amqp.Return, 16))
	go func() {
		for r := range returns {
			p.logger.Warn("visit event unroutable: no queue bound to the exchange",
				slog.String("event_id", r.MessageId),
				slog.Int("reply_code", int(r.ReplyCode)),
				slog.String("reply_text", r.ReplyText))
			if p.onUnroutable != nil {
				p.onUnroutable()
			}
		}
	}()

	blocking := conn.NotifyBlocked(make(chan amqp.Blocking, 4))
	go func() {
		for b := range blocking {
			p.mu.Lock()
			p.blocked = b.Active
			p.mu.Unlock()
			if b.Active {
				p.logger.Warn("rabbitmq blocked publishing", slog.String("reason", b.Reason))
			} else {
				p.logger.Info("rabbitmq unblocked publishing")
			}
		}
	}()

	p.setChannel(conn, ch)
	return conn, closed, nil
}

// dial is amqp.DefaultDial with cancellation by Close.
func (p *Publisher) dial(network, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: dialTimeout}
	conn, err := d.DialContext(p.stopCtx, network, addr)
	if err != nil {
		return nil, err
	}
	// Bound the AMQP handshake; the library clears the deadline once open.
	if err := conn.SetDeadline(time.Now().Add(dialTimeout)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func (p *Publisher) setChannel(conn *amqp.Connection, ch *amqp.Channel) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.conn, p.ch, p.blocked = conn, ch, false
}
