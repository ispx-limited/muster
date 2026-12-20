package events

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/ispx-limited/muster/internal/egress"
)

// NATS publishes each event on a subject built from a template, where
// {type} is replaced by the event type. The message ID header carries
// the event ID, so a JetStream stream drops a repeat.
type NATS struct {
	nc      *nats.Conn
	subject string
}

// NewNATS connects to url.
func NewNATS(url, subject string, opts ...nats.Option) (*NATS, error) {
	if subject == "" {
		subject = "muster.events.{type}"
	}
	nc, err := nats.Connect(url, append([]nats.Option{nats.Name("muster"), nats.MaxReconnects(-1)}, opts...)...)
	if err != nil {
		return nil, fmt.Errorf("events: nats: %w", err)
	}
	return &NATS{nc: nc, subject: subject}, nil
}

// Send implements Output.
func (n *NATS) Send(_ context.Context, e Encoded) error {
	msg := nats.NewMsg(strings.ReplaceAll(n.subject, "{type}", e.Type))
	msg.Data = e.JSON
	msg.Header.Set(nats.MsgIdHdr, e.ID)
	msg.Header.Set("Content-Type", "application/cloudevents+json")
	return n.nc.PublishMsg(msg)
}

// Close implements Output.
func (n *NATS) Close() error {
	return n.nc.Drain()
}

// Webhook POSTs each event to a URL. With a secret, the body is signed
// with HMAC-SHA256 in the Muster-Signature header, so the receiver can
// tell the event came from this instance.
type Webhook struct {
	url    string
	secret []byte
	client *http.Client
}

// NewWebhook returns a webhook output. It reaches no loopback,
// link-local or multicast address unless allow names it, and follows no
// redirect.
func NewWebhook(url, secret string, allow ...string) (*Webhook, error) {
	policy, err := egress.New(allow...)
	if err != nil {
		return nil, err
	}
	w := &Webhook{url: url, client: policy.Client(10 * time.Second)}
	if secret != "" {
		w.secret = []byte(secret)
	}
	return w, nil
}

// Send implements Output. Anything but a 2xx is a failure.
func (w *Webhook) Send(ctx context.Context, e Encoded) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.url, bytes.NewReader(e.JSON))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/cloudevents+json")
	if w.secret != nil {
		mac := hmac.New(sha256.New, w.secret)
		mac.Write(e.JSON)
		req.Header.Set("Muster-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("events: webhook answered %d", resp.StatusCode)
	}
	return nil
}

// Close implements Output.
func (w *Webhook) Close() error {
	w.client.CloseIdleConnections()
	return nil
}
