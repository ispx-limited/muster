package events

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
)

type memOutput struct {
	mu   sync.Mutex
	got  []Encoded
	gate chan struct{}
	fail bool
}

func (m *memOutput) Send(_ context.Context, e Encoded) error {
	if m.gate != nil {
		<-m.gate
	}
	if m.fail {
		return errors.New("down")
	}
	m.mu.Lock()
	m.got = append(m.got, e)
	m.mu.Unlock()
	return nil
}
func (m *memOutput) Close() error { return nil }
func (m *memOutput) count() int   { m.mu.Lock(); defer m.mu.Unlock(); return len(m.got) }

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestEnvelopeAndFilters(t *testing.T) {
	b := NewBus("muster/acs-1", nil)
	all, usp := &memOutput{}, &memOutput{}
	b.AddOutput("all", all, nil, 10)
	b.AddOutput("usp", usp, []string{"muster.usp.*"}, 10)

	b.Publish("muster.cwmp.inform", "00259E-ABC", map[string]int{"retry_count": 0})
	b.Publish("muster.usp.notify", "os::00259E-ABC", map[string]string{"msg_id": "n-1"})
	eventually(t, "delivery", func() bool { return all.count() == 2 && usp.count() == 1 })

	var env Envelope
	if err := json.Unmarshal(all.got[0].JSON, &env); err != nil {
		t.Fatal(err)
	}
	if env.SpecVersion != "1.0" || env.Source != "muster/acs-1" || env.Type != "muster.cwmp.inform" ||
		env.Subject != "00259E-ABC" || env.ID == "" || env.Time.IsZero() || env.DataContentType != "application/json" ||
		string(env.Data) != `{"retry_count":0}` {
		t.Errorf("envelope = %+v", env)
	}
	if usp.got[0].Type != "muster.usp.notify" {
		t.Errorf("filtered output got %s", usp.got[0].Type)
	}
	b.Close()
}

func TestSlowOutputDropsOldestAndHoldsNothingBack(t *testing.T) {
	b := NewBus("muster/x", nil)
	slow := &memOutput{gate: make(chan struct{})}
	fast := &memOutput{}
	stats := b.AddOutput("slow", slow, nil, 2)
	b.AddOutput("fast", fast, nil, 100)

	start := time.Now()
	for i := 0; i < 50; i++ {
		b.Publish("muster.test", "", i)
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Errorf("publishing blocked for %v", time.Since(start))
	}
	eventually(t, "fast output", func() bool { return fast.count() == 50 })
	if stats.Dropped.Load() < 45 {
		t.Errorf("dropped = %d", stats.Dropped.Load())
	}
	close(slow.gate)
	eventually(t, "slow output", func() bool { return slow.count() >= 2 })
	// The newest events survived, not the oldest.
	var last int
	json.Unmarshal(mustData(t, slow.got[slow.count()-1].JSON), &last)
	if last != 49 {
		t.Errorf("last delivered = %d, want 49", last)
	}
}

func mustData(t *testing.T, raw []byte) []byte {
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatal(err)
	}
	return env.Data
}

func TestFailuresAreCounted(t *testing.T) {
	b := NewBus("muster/x", nil)
	stats := b.AddOutput("down", &memOutput{fail: true}, nil, 10)
	b.Publish("muster.test", "", 1)
	eventually(t, "failure", func() bool { return stats.Failed.Load() == 1 })
}

func TestSubscription(t *testing.T) {
	b := NewBus("muster/x", nil)
	s := b.Subscribe([]string{"muster.cwmp.*"}, "dev-1", 4)
	b.Publish("muster.cwmp.inform", "dev-2", 1)
	b.Publish("muster.usp.notify", "dev-1", 1)
	b.Publish("muster.cwmp.inform", "dev-1", 1)
	select {
	case e := <-s.Events():
		if e.Type != "muster.cwmp.inform" || e.Subject != "dev-1" {
			t.Errorf("got %+v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("nothing delivered")
	}
	for i := 0; i < 10; i++ {
		b.Publish("muster.cwmp.inform", "dev-1", i)
	}
	if s.Dropped.Load() != 6 {
		t.Errorf("dropped = %d, want 6", s.Dropped.Load())
	}
	s.Close()
	if _, open := <-drain(s.Events()); open {
		t.Error("stream still open")
	}
}

func drain(ch <-chan Encoded) <-chan Encoded {
	for range len(ch) {
		<-ch
	}
	return ch
}

func TestWebhookSignsAndRejectsNon2xx(t *testing.T) {
	var body []byte
	var sig string
	code := http.StatusAccepted
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		sig = r.Header.Get("Muster-Signature")
		if r.Header.Get("Content-Type") != "application/cloudevents+json" {
			t.Errorf("content type %q", r.Header.Get("Content-Type"))
		}
		w.WriteHeader(code)
	}))
	defer srv.Close()
	w, _ := NewWebhook(srv.URL, "shh", "127.0.0.0/8")
	e := Encoded{ID: "1", Type: "t", JSON: []byte(`{"id":"1"}`)}
	if err := w.Send(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, []byte("shh"))
	mac.Write(body)
	if sig != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
		t.Errorf("signature %q", sig)
	}
	code = http.StatusInternalServerError
	if err := w.Send(context.Background(), e); err == nil {
		t.Error("500 was taken as delivered")
	}
}

func TestNATSOutput(t *testing.T) {
	ns, err := natsserver.NewServer(&natsserver.Options{Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true})
	if err != nil {
		t.Fatal(err)
	}
	go ns.Start()
	defer ns.Shutdown()
	if !ns.ReadyForConnections(2 * time.Second) {
		t.Fatal("nats not ready")
	}
	sub, _ := nats.Connect(ns.ClientURL())
	defer sub.Close()
	got := make(chan *nats.Msg, 1)
	sub.Subscribe("muster.events.>", func(m *nats.Msg) { got <- m })
	sub.Flush()

	out, err := NewNATS(ns.ClientURL(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if err := out.Send(context.Background(), Encoded{ID: "abc", Type: "muster.cwmp.inform", JSON: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-got:
		if m.Subject != "muster.events.muster.cwmp.inform" || m.Header.Get(nats.MsgIdHdr) != "abc" {
			t.Errorf("subject %s, id %q", m.Subject, m.Header.Get(nats.MsgIdHdr))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("nothing received")
	}
}

func TestWebhookToAnInternalAddressIsRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("a webhook reached a loopback address")
	}))
	defer srv.Close()
	w, _ := NewWebhook(srv.URL, "")
	if err := w.Send(context.Background(), Encoded{JSON: []byte("{}")}); err == nil {
		t.Error("delivered to loopback")
	}
}
