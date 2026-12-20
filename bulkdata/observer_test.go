package bulkdata_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ispx-limited/muster/bulkdata"
)

type recordingObserver struct {
	bulkdata.NopObserver
	mu       sync.Mutex
	rejected []string
	failed   []string
	mirrored []string
}

func (o *recordingObserver) Rejected(u string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.rejected = append(o.rejected, u)
}

func (o *recordingObserver) PublishFailed(d bulkdata.Device, _ error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.failed = append(o.failed, d.ID)
}

func (o *recordingObserver) Mirrored(outcome string, _ int, _ error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.mirrored = append(o.mirrored, outcome)
}

func TestObserverHearsRejectionsAndFailedHandOffs(t *testing.T) {
	obs := &recordingObserver{}
	sink := &capturingSink{err: errors.New("stream down")}
	h := &bulkdata.Handler[bulkdata.Parameter]{Auth: stubAuth{"cpe-1", "secret"}, Sink: sink, Observer: obs}

	if rec := post(h, oneReport, "cpe-1", "wrong"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d", rec.Code)
	}
	if rec := post(h, oneReport, "cpe-1", "secret"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("sink failure: %d", rec.Code)
	}
	if len(obs.rejected) != 1 || obs.rejected[0] != "cpe-1" {
		t.Errorf("rejected = %v", obs.rejected)
	}
	if len(obs.failed) != 1 || obs.failed[0] != testDevice.ID {
		t.Errorf("failed = %v", obs.failed)
	}
}

func TestDefaultRealm(t *testing.T) {
	h := newHandler(stubAuth{"cpe-1", "secret"}, &capturingSink{}, bulkdata.Limits{})
	rec := post(h, oneReport, "", "")
	if got := rec.Header().Get("WWW-Authenticate"); got != `Basic realm="muster-bulkdata", charset="UTF-8"` {
		t.Fatalf("challenge = %q", got)
	}
	h = &bulkdata.Handler[bulkdata.Parameter]{Auth: stubAuth{"cpe-1", "secret"}, Sink: &capturingSink{}, Realm: "acs"}
	if got := post(h, oneReport, "", "").Header().Get("WWW-Authenticate"); got != `Basic realm="acs", charset="UTF-8"` {
		t.Fatalf("challenge = %q", got)
	}
}

// sharedMarks stands in for a mark kept outside the process.
type sharedMarks struct {
	calls int
	inner bulkdata.LocalMarks
}

func (m *sharedMarks) AdvanceAll(ctx context.Context, key string, times []time.Time) ([]bool, func()) {
	m.calls++
	return m.inner.AdvanceAll(ctx, key, times)
}

func TestAHostsMarksDropRetransmissions(t *testing.T) {
	marks := &sharedMarks{}
	sink := &capturingSink{}
	h := &bulkdata.Handler[bulkdata.Parameter]{Auth: stubAuth{"cpe-1", "secret"}, Sink: sink, Marks: marks}
	for range 2 {
		if rec := post(h, oneReport, "cpe-1", "secret"); rec.Code != http.StatusNoContent {
			t.Fatalf("report: %d", rec.Code)
		}
	}
	if marks.calls != 2 || sink.calls != 1 {
		t.Fatalf("marks consulted %d times, sink called %d times; want 2 and 1", marks.calls, sink.calls)
	}
}

func TestMirrorSendsItsUserAgentAndReportsOutcomes(t *testing.T) {
	agents := make(chan string, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agents <- r.Header.Get("User-Agent")
		if strings.Contains(r.URL.Path, "refuse") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	for _, tc := range []struct{ path, agent, want, outcome string }{
		{"/ok", "", "muster-bulkdata-mirror", "sent"},
		{"/refuse", "acs-mirror", "acs-mirror", "refused"},
	} {
		obs := &recordingObserver{}
		m := &bulkdata.Mirror{URL: srv.URL + tc.path, UserAgent: tc.agent, Observer: obs}
		ctx, cancel := context.WithCancel(context.Background())
		go m.Run(ctx)
		h := &bulkdata.Handler[bulkdata.Parameter]{Auth: stubAuth{"cpe-1", "secret"}, Sink: &capturingSink{}, Mirror: m}
		if rec := post(h, oneReport, "cpe-1", "secret"); rec.Code != http.StatusNoContent {
			t.Fatalf("report: %d", rec.Code)
		}
		select {
		case got := <-agents:
			if got != tc.want {
				t.Errorf("User-Agent = %q, want %q", got, tc.want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("mirror sent nothing")
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			obs.mu.Lock()
			n := len(obs.mirrored)
			obs.mu.Unlock()
			if n > 0 || time.Now().After(deadline) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
		obs.mu.Lock()
		if len(obs.mirrored) != 1 || obs.mirrored[0] != tc.outcome {
			t.Errorf("%s: outcomes = %v, want [%s]", tc.path, obs.mirrored, tc.outcome)
		}
		obs.mu.Unlock()
	}
}
