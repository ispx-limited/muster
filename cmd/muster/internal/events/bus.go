// Package events is how the binary reports what happened: every event
// is a CloudEvents 1.0 JSON object, encoded once and handed to each
// output and each live stream.
//
// Delivery is at most once. An output has a bounded buffer; when it is
// full the oldest event is dropped and counted, so a slow output never
// holds back a device's request or another output.
package events

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Envelope is a CloudEvents 1.0 event in the structured JSON mode.
type Envelope struct {
	SpecVersion     string          `json:"specversion"`
	ID              string          `json:"id"`
	Source          string          `json:"source"`
	Type            string          `json:"type"`
	Subject         string          `json:"subject,omitempty"`
	Time            time.Time       `json:"time"`
	DataContentType string          `json:"datacontenttype"`
	Data            json.RawMessage `json:"data"`
}

// Encoded is an event as it leaves: the envelope's fields an output
// routes on, and the bytes.
type Encoded struct {
	ID      string
	Type    string
	Subject string
	JSON    []byte
}

// Output sends encoded events somewhere. Send is called from one
// goroutine per output.
type Output interface {
	Send(ctx context.Context, e Encoded) error
	Close() error
}

// Bus encodes events and fans them out.
type Bus struct {
	source string
	logger *slog.Logger

	outputs []*runner

	mu   sync.Mutex
	subs map[*Subscription]struct{}
}

// NewBus returns a Bus whose events carry source.
func NewBus(source string, logger *slog.Logger) *Bus {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Bus{source: source, logger: logger, subs: make(map[*Subscription]struct{})}
}

// AddOutput starts delivering events of the given types (all when
// empty; a trailing * matches a prefix) to out, with buffer events of
// slack.
func (b *Bus) AddOutput(name string, out Output, types []string, buffer int) *Stats {
	if buffer <= 0 {
		buffer = 1000
	}
	r := &runner{name: name, out: out, filter: newFilter(types, ""), queue: make(chan Encoded, buffer), done: make(chan struct{}), logger: b.logger}
	b.outputs = append(b.outputs, r)
	go r.run()
	return &r.stats
}

// Close drains nothing: it stops every output and closes it.
func (b *Bus) Close() {
	for _, r := range b.outputs {
		close(r.queue)
		<-r.done
		_ = r.out.Close()
	}
	b.mu.Lock()
	for s := range b.subs {
		s.close()
	}
	b.mu.Unlock()
}

// Publish encodes one event and hands it on. It never blocks.
func (b *Bus) Publish(eventType, subject string, data any) {
	payload, err := json.Marshal(data)
	if err != nil {
		b.logger.Error("events: encode", "type", eventType, "err", err)
		return
	}
	env := Envelope{
		SpecVersion: "1.0", ID: newID(), Source: b.source, Type: eventType, Subject: subject,
		Time: time.Now().UTC(), DataContentType: "application/json", Data: payload,
	}
	raw, _ := json.Marshal(env)
	e := Encoded{ID: env.ID, Type: eventType, Subject: subject, JSON: raw}

	for _, r := range b.outputs {
		if r.filter.match(e) {
			r.offer(e)
		}
	}
	b.mu.Lock()
	for s := range b.subs {
		if s.filter.match(e) {
			s.offer(e)
		}
	}
	b.mu.Unlock()
}

// Stats counts what an output or a stream did.
type Stats struct {
	Sent    atomic.Uint64
	Dropped atomic.Uint64
	Failed  atomic.Uint64
}

// OutputStats returns each output's counters by name.
func (b *Bus) OutputStats() map[string]*Stats {
	out := make(map[string]*Stats, len(b.outputs))
	for _, r := range b.outputs {
		out[r.name] = &r.stats
	}
	return out
}

type runner struct {
	name   string
	out    Output
	filter filter
	queue  chan Encoded
	done   chan struct{}
	stats  Stats
	logger *slog.Logger
}

// offer queues e, dropping the oldest event when the buffer is full.
func (r *runner) offer(e Encoded) {
	for {
		select {
		case r.queue <- e:
			return
		default:
		}
		select {
		case <-r.queue:
			r.stats.Dropped.Add(1)
		default:
		}
	}
}

func (r *runner) run() {
	defer close(r.done)
	for e := range r.queue {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := r.out.Send(ctx, e)
		cancel()
		if err != nil {
			r.stats.Failed.Add(1)
			r.logger.Warn("events: output failed", "output", r.name, "type", e.Type, "err", err)
			continue
		}
		r.stats.Sent.Add(1)
	}
}

// Subscription is one live stream of events.
type Subscription struct {
	b      *Bus
	filter filter
	ch     chan Encoded
	once   sync.Once
	// Dropped counts events this stream fell too far behind to get.
	Dropped atomic.Uint64
}

// Subscribe opens a live stream of the given types and subject (either
// empty for all). Events before it opened are not replayed.
func (b *Bus) Subscribe(types []string, subject string, buffer int) *Subscription {
	if buffer <= 0 {
		buffer = 256
	}
	s := &Subscription{b: b, filter: newFilter(types, subject), ch: make(chan Encoded, buffer)}
	b.mu.Lock()
	b.subs[s] = struct{}{}
	b.mu.Unlock()
	return s
}

// Events delivers the stream. It is closed when the subscription is.
func (s *Subscription) Events() <-chan Encoded { return s.ch }

// Close ends the stream.
func (s *Subscription) Close() {
	s.b.mu.Lock()
	delete(s.b.subs, s)
	s.b.mu.Unlock()
	s.close()
}

func (s *Subscription) close() { s.once.Do(func() { close(s.ch) }) }

// offer is called with the bus lock held, so it never blocks.
func (s *Subscription) offer(e Encoded) {
	select {
	case s.ch <- e:
	default:
		s.Dropped.Add(1)
	}
}

type filter struct {
	exact    map[string]bool
	prefixes []string
	subject  string
}

func newFilter(types []string, subject string) filter {
	f := filter{subject: subject}
	for _, t := range types {
		if p, ok := strings.CutSuffix(t, "*"); ok {
			f.prefixes = append(f.prefixes, p)
			continue
		}
		if f.exact == nil {
			f.exact = make(map[string]bool)
		}
		f.exact[t] = true
	}
	return f
}

func (f filter) match(e Encoded) bool {
	if f.subject != "" && e.Subject != f.subject {
		return false
	}
	if f.exact == nil && f.prefixes == nil {
		return true
	}
	if f.exact[e.Type] {
		return true
	}
	for _, p := range f.prefixes {
		if strings.HasPrefix(e.Type, p) {
			return true
		}
	}
	return false
}

// newID is time-ordered then random, so IDs sort by when they were made.
func newID() string {
	var b [16]byte
	now := uint64(time.Now().UnixNano())
	for i := 7; i >= 0; i-- {
		b[i] = byte(now)
		now >>= 8
	}
	_, _ = rand.Read(b[8:])
	return hex.EncodeToString(b[:])
}
