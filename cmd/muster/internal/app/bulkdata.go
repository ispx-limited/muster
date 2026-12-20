package app

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/ispx-limited/muster/bulkdata"
	"github.com/ispx-limited/muster/cmd/muster/internal/events"
	"github.com/ispx-limited/muster/cmd/muster/internal/store"
)

// BulkDataConfig is the HTTP bulk data collector.
type BulkDataConfig struct {
	Realm  string
	Mirror *bulkdata.Mirror
}

// newBulkData serves /bulkdata, where a device's own Bulk Data profile
// posts, and /bulkdata/<app>, where an app on the device posts its
// reports and asks for its settings. muster holds no settings, so a
// request for them is answered 204 once the credential is checked.
func newBulkData(cfg BulkDataConfig, st *store.Store, bus *events.Bus, logger *slog.Logger) http.Handler {
	accounts := bulkAccounts{store: st}
	h := &bulkdata.Handler[events.BulkParameter]{
		Auth:         accounts,
		Sink:         bulkSink{bus: bus},
		NewParameter: events.NewBulkParameter,
		PathOf:       events.BulkParameterPath,
		Realm:        cfg.Realm,
		Mirror:       cfg.Mirror,
		Logger:       logger,
	}
	mux := http.NewServeMux()
	mux.Handle("/bulkdata", h)
	mux.Handle("POST /bulkdata/{app}", h)
	mux.Handle("GET /bulkdata/{app}", &bulkdata.SettingsHandler{Auth: accounts, Realm: cfg.Realm})
	return mux
}

// bulkAccounts admits a report whose Basic user name is a device's ID and
// whose password is that device's bulkdata_password.
type bulkAccounts struct{ store *store.Store }

func (a bulkAccounts) Authenticate(ctx context.Context, username, password string) (bulkdata.Device, bool) {
	c, err := a.store.CWMPCredential(ctx, username)
	if err != nil || c.BulkDataPassword == "" {
		return bulkdata.Device{}, false
	}
	if subtle.ConstantTimeCompare([]byte(c.BulkDataPassword), []byte(password)) != 1 {
		return bulkdata.Device{}, false
	}
	d := bulkdata.Device{ID: username}
	if known, err := a.store.CWMPDevice(ctx, username); err == nil {
		d.OUI, d.SerialNumber = known.OUI, known.SerialNumber
	} else if !errors.Is(err, store.ErrNotFound) {
		return bulkdata.Device{}, false
	} else {
		// A device that has not informed yet: its ID names its OUI first
		// and its serial number last.
		d.OUI, _, _ = strings.Cut(username, "-")
		if i := strings.LastIndex(username, "-"); i >= 0 {
			d.SerialNumber, _ = url.PathUnescape(username[i+1:])
		}
	}
	return d, true
}

type bulkSink struct{ bus *events.Bus }

func (k bulkSink) Publish(_ context.Context, d bulkdata.Device, app string, entries []bulkdata.Entry[events.BulkParameter]) error {
	events.BulkData(k.bus, d, app, entries)
	return nil
}
