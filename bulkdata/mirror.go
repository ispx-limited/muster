package bulkdata

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"
)

// Mirror sends a copy of every report the collector accepts to another
// collector: an analytics service that the devices themselves cannot
// reach, because on many networks the ACS is the only address a gateway
// may talk to.
//
// It never holds up ingestion and never grows. Offer only appends to an
// in-memory queue bounded in bytes; when a report does not fit, the oldest
// queued reports are dropped to make room, and counted. One worker sends
// the queue in order with a short timeout and no retries: a report the
// mirror refuses or cannot take in time is dropped, and counted. Nothing
// is written to disk. The collector's own hand-off of the report is
// unaffected by anything the mirror does.
type Mirror struct {
	// URL receives a POST per report, the body unchanged.
	URL string
	// Token, when set, is sent as a Bearer token.
	Token string
	// Apps limits the mirror to reports posted to /bulkdata/<app> for
	// these apps; empty mirrors every report, a device's own Bulk Data
	// profile's included.
	Apps []string
	// MaxQueueBytes bounds the queue; 0 is DefaultMirrorQueueBytes.
	MaxQueueBytes int
	// Timeout bounds one send; 0 is DefaultMirrorTimeout.
	Timeout time.Duration
	Client  *http.Client
	// UserAgent is sent with each report. Default
	// "muster-bulkdata-mirror".
	UserAgent string
	// Observer hears each report's outcome and the queue's size. Nil
	// logs refusals and failures to Logger at debug level.
	Observer Observer
	Logger   *slog.Logger

	once     sync.Once
	observer Observer
	mu       sync.Mutex
	queue    []mirrored
	bytes    int
	wake     chan struct{}
}

// Defaults: 8 MiB holds a few hundred windows of a reflex gateway, enough
// to ride over a mirror's restart, and is the most the mirror can cost.
const (
	DefaultMirrorQueueBytes = 8 << 20
	DefaultMirrorTimeout    = 5 * time.Second
)

type mirrored struct {
	body        []byte
	device      Device
	app         string
	contentType string
}

func (m *Mirror) init() {
	m.once.Do(func() {
		if m.MaxQueueBytes <= 0 {
			m.MaxQueueBytes = DefaultMirrorQueueBytes
		}
		if m.Timeout <= 0 {
			m.Timeout = DefaultMirrorTimeout
		}
		if m.Client == nil {
			m.Client = &http.Client{}
		}
		if m.UserAgent == "" {
			m.UserAgent = "muster-bulkdata-mirror"
		}
		m.observer = m.Observer
		if m.observer == nil {
			m.observer = logObserver{logger(m.Logger)}
		}
		m.wake = make(chan struct{}, 1)
	})
}

// Wants reports whether reports posted for app are mirrored; app is empty
// for the bare /bulkdata path.
func (m *Mirror) Wants(app string) bool {
	return len(m.Apps) == 0 || slices.Contains(m.Apps, app)
}

// Offer queues a report for the mirror and returns at once. body must not
// be modified afterwards.
func (m *Mirror) Offer(body []byte, d Device, app, contentType string) {
	m.init()
	if len(body) > m.MaxQueueBytes {
		m.observer.Mirrored("dropped", 0, nil)
		return
	}
	m.mu.Lock()
	for m.bytes+len(body) > m.MaxQueueBytes && len(m.queue) > 0 {
		m.bytes -= len(m.queue[0].body)
		m.queue[0] = mirrored{}
		m.queue = m.queue[1:]
		m.observer.Mirrored("dropped", 0, nil)
	}
	m.queue = append(m.queue, mirrored{body: body, device: d, app: app, contentType: contentType})
	m.bytes += len(body)
	m.observer.MirrorQueue(m.bytes)
	m.mu.Unlock()
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Mirror) next() (mirrored, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.queue) == 0 {
		return mirrored{}, false
	}
	it := m.queue[0]
	m.queue[0] = mirrored{}
	m.queue = m.queue[1:]
	m.bytes -= len(it.body)
	m.observer.MirrorQueue(m.bytes)
	return it, true
}

// Run sends queued reports until ctx ends.
func (m *Mirror) Run(ctx context.Context) {
	m.init()
	for {
		it, ok := m.next()
		if !ok {
			select {
			case <-ctx.Done():
				return
			case <-m.wake:
				continue
			}
		}
		m.send(ctx, it)
	}
}

func (m *Mirror) send(ctx context.Context, it mirrored) {
	sctx, cancel := context.WithTimeout(ctx, m.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(sctx, http.MethodPost, m.URL, bytes.NewReader(it.body))
	if err != nil {
		m.observer.Mirrored("failed", 0, err)
		return
	}
	ct := it.contentType
	if ct == "" {
		ct = "application/json"
	}
	req.Header.Set("Content-Type", ct)
	req.Header.Set("User-Agent", m.UserAgent)
	if m.Token != "" {
		req.Header.Set("Authorization", "Bearer "+m.Token)
	}
	// Who sent it, which the mirror cannot learn from the report: the
	// device the credential resolved to.
	req.Header.Set("X-Device-SerialNumber", it.device.SerialNumber)
	req.Header.Set("X-Device-OUI", it.device.OUI)
	if it.app != "" {
		req.Header.Set("X-Device-App", it.app)
	}
	resp, err := m.Client.Do(req)
	if err != nil {
		m.observer.Mirrored("failed", 0, err)
		return
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		m.observer.Mirrored("refused", resp.StatusCode, nil)
		return
	}
	m.observer.Mirrored("sent", resp.StatusCode, nil)
}
