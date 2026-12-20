package bulkdata_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ispx-limited/muster/bulkdata"
)

type received struct {
	body, auth, serial, oui, app string
}

// mirrorTarget records what it is sent, after an optional delay.
func mirrorTarget(t *testing.T, delay time.Duration) (*httptest.Server, func() []received) {
	t.Helper()
	var mu sync.Mutex
	var got []received
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(delay)
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, received{string(b), r.Header.Get("Authorization"), r.Header.Get("X-Device-SerialNumber"), r.Header.Get("X-Device-OUI"), r.Header.Get("X-Device-App")})
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []received {
		mu.Lock()
		defer mu.Unlock()
		return append([]received(nil), got...)
	}
}

// routed mounts the handler as the bulkdata role does, so the app is
// the last path segment.
func routed(h http.Handler) *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("/bulkdata", h)
	mux.Handle("POST /bulkdata/{app}", h)
	return mux
}

func postTo(h http.Handler, path, body string) int {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.SetBasicAuth("cpe-1", "secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func waitFor(t *testing.T, n int, got func() []received) []received {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if r := got(); len(r) >= n {
			return r
		}
		time.Sleep(10 * time.Millisecond)
	}
	return got()
}

func TestTheMirrorGetsTheReportAndWhoSentIt(t *testing.T) {
	srv, got := mirrorTarget(t, 0)
	m := &bulkdata.Mirror{URL: srv.URL, Token: "mirror-token", Apps: []string{"reflex"}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Run(ctx)
	h := newHandler(stubAuth{"cpe-1", "secret"}, &capturingSink{}, bulkdata.Limits{})
	h.Mirror = m
	mux := routed(h)

	if c := postTo(mux, "/bulkdata/reflex", oneReport); c != http.StatusNoContent {
		t.Fatalf("report: %d", c)
	}
	// Another app, and a device's own profile: not asked for.
	other := strings.Replace(oneReport, "1755777600", "1755777660", 1)
	postTo(mux, "/bulkdata/other", other)
	postTo(mux, "/bulkdata", strings.Replace(oneReport, "1755777600", "1755777720", 1))
	// A redelivery brings nothing new and is not mirrored again.
	postTo(mux, "/bulkdata/reflex", oneReport)

	waitFor(t, 1, got)
	// Give anything wrongly mirrored time to arrive too.
	time.Sleep(100 * time.Millisecond)
	r := got()
	if len(r) != 1 {
		t.Fatalf("mirrored %d reports, want 1: %+v", len(r), r)
	}
	if r[0].body != oneReport || r[0].auth != "Bearer mirror-token" || r[0].serial != "SN1" || r[0].oui != "0000C5" || r[0].app != "reflex" {
		t.Errorf("mirrored %+v", r[0])
	}
}

func TestASlowMirrorDoesNotSlowIngestion(t *testing.T) {
	srv, _ := mirrorTarget(t, 2*time.Second)
	m := &bulkdata.Mirror{URL: srv.URL}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Run(ctx)
	// The device's own rate limit is not what this measures.
	h := newHandler(stubAuth{"cpe-1", "secret"}, &capturingSink{}, bulkdata.Limits{ReportsPerMinute: 600, BurstReports: 100})
	h.Mirror = m
	mux := routed(h)
	start := time.Now()
	for i := 0; i < 20; i++ {
		body := strings.Replace(oneReport, "1755777600", itoa(1755777600+i*60), 1)
		if c := postTo(mux, "/bulkdata/reflex", body); c != http.StatusNoContent {
			t.Fatalf("report %d: %d", i, c)
		}
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Errorf("20 reports took %v with a mirror that answers in 2s", d)
	}
}

func TestAMirrorThatIsDownLosesReportsNotHerder(t *testing.T) {
	m := &bulkdata.Mirror{URL: "http://127.0.0.1:1/ingest", Timeout: 200 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Run(ctx)
	sink := &capturingSink{}
	h := newHandler(stubAuth{"cpe-1", "secret"}, sink, bulkdata.Limits{})
	h.Mirror = m
	if c := postTo(routed(h), "/bulkdata/reflex", oneReport); c != http.StatusNoContent || len(sink.entries) != 1 {
		t.Errorf("code %d, stored %d", c, len(sink.entries))
	}
}

func itoa(n int) string {
	const digits = "0123456789"
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{digits[n%10]}, b...)
		n /= 10
	}
	return string(b)
}
