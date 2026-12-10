// Package events publishes visit events to RabbitMQ for Link Service.
// The contract is described in docs/contracts/visit-event.md.
package events

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"time"
)

// Topology agreed with Link Service.
const (
	Exchange     = "link.events"
	ExchangeKind = "topic"
	RoutingKey   = "link.visited"
)

// SchemaVersion of the event body; an incompatible change needs a new version.
const SchemaVersion = 1

// Visit is a successful transition by a short link.
type Visit struct {
	// LinkID comes from the authorize response.
	LinkID string
	// VisitedAt is the moment Link Service allowed the transition.
	VisitedAt time.Time
	// RequestID of the public request, for tracing.
	RequestID string
}

// body is the JSON payload consumed by Link Service.
type body struct {
	SchemaVersion int    `json:"schema_version"`
	EventID       string `json:"event_id"`
	LinkID        string `json:"link_id"`
	VisitedAt     string `json:"visited_at"`
}

// visitedAtLayout is RFC 3339 in UTC with milliseconds.
const visitedAtLayout = "2006-01-02T15:04:05.000Z"

// newUUIDv7 returns a time-ordered UUID (RFC 9562): 48-bit Unix milliseconds,
// version 7, variant 10, random rest. Time ordering keeps the event_id index
// of Link Service compact.
func newUUIDv7(now time.Time) string {
	var b [16]byte
	var ms [8]byte
	binary.BigEndian.PutUint64(ms[:], uint64(now.UnixMilli())) //nolint:gosec // G115: Unix time in ms is positive
	copy(b[:6], ms[2:])
	_, _ = rand.Read(b[6:]) // crypto/rand.Read never fails on supported platforms
	b[6] = b[6]&0x0f | 0x70
	b[8] = b[8]&0x3f | 0x80

	var out [36]byte
	hex.Encode(out[0:8], b[0:4])
	out[8] = '-'
	hex.Encode(out[9:13], b[4:6])
	out[13] = '-'
	hex.Encode(out[14:18], b[6:8])
	out[18] = '-'
	hex.Encode(out[19:23], b[8:10])
	out[23] = '-'
	hex.Encode(out[24:], b[10:])
	return string(out[:])
}
