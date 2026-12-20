package bulkdata_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ispx-limited/muster/bulkdata"
)

type stubSettings map[string]string

func (s stubSettings) SettingsFor(_ context.Context, d bulkdata.Device, app string) ([]byte, bool) {
	doc, ok := s[d.SerialNumber+"/"+app]
	return []byte(doc), ok
}

func settingsMux(src bulkdata.SettingsSource) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /bulkdata/{app}", &bulkdata.SettingsHandler{
		Auth:     stubAuth{user: "0000c5-SN1", pass: "s3cret"},
		Settings: src,
	})
	return mux
}

func get(h http.Handler, path, user, pass string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if user != "" {
		req.SetBasicAuth(user, pass)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAnAppIsGivenItsOwnDevicesSettings(t *testing.T) {
	h := settingsMux(stubSettings{"SN1/reflex": `{"WindowSeconds":300}`})

	rec := get(h, "/bulkdata/reflex", "0000c5-SN1", "s3cret")
	if rec.Code != http.StatusOK || rec.Body.String() != `{"WindowSeconds":300}` {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("content type %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("cache control %q", cc)
	}

	// Nothing written for this app on this device: the app keeps what
	// it has.
	if rec := get(h, "/bulkdata/another", "0000c5-SN1", "s3cret"); rec.Code != http.StatusNoContent {
		t.Fatalf("an app with no document: %d", rec.Code)
	}
}

func TestSettingsNeedTheDevicesCredential(t *testing.T) {
	h := settingsMux(stubSettings{"SN1/reflex": `{}`})
	for name, cred := range map[string][2]string{
		"none":           {"", ""},
		"wrong password": {"0000c5-SN1", "nope"},
		"unknown device": {"0000c5-SN2", "s3cret"},
	} {
		rec := get(h, "/bulkdata/reflex", cred[0], cred[1])
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: got %d", name, rec.Code)
		}
		if rec.Body.Len() > 0 && rec.Body.String() != "unauthorized\n" {
			t.Errorf("%s: a refusal carried %q", name, rec.Body.String())
		}
	}
}

func TestSettingsWithNoSourceAnswerNothing(t *testing.T) {
	if rec := get(settingsMux(nil), "/bulkdata/reflex", "0000c5-SN1", "s3cret"); rec.Code != http.StatusNoContent {
		t.Fatalf("got %d", rec.Code)
	}
}
