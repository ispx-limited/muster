package bulkdata

import (
	"context"
	"net/http"
)

// SettingsSource answers what an app on a device should be doing: the
// document an operator wrote for that app and the devices it matches.
// False when there is none for this device.
type SettingsSource interface {
	SettingsFor(ctx context.Context, d Device, app string) (document []byte, ok bool)
}

// SettingsHandler serves an app its settings.
//
// An app on a gateway with no USP agent cannot be told anything: the
// ACS reaches the gateway, not the app. So the app asks, at the address
// it already reports to and with the credential it already reports
// with, and the answer is the operator's document for that device. The
// app name is the last segment of the path, which is the same URL the
// app posts its reports to.
//
// Identity is the credential, exactly as for a report. `200` carries
// the document as JSON; `204` means the operator has written nothing
// for this app on this device, and the app keeps what it has.
type SettingsHandler struct {
	Auth     Authenticator
	Settings SettingsSource

	// Realm is the Basic auth realm offered on a challenge. Default
	// DefaultRealm.
	Realm string
}

func (h *SettingsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	auth := h.Auth
	if auth == nil {
		auth = DenyAll{}
	}
	username, password, ok := r.BasicAuth()
	var device Device
	if ok {
		device, ok = auth.Authenticate(r.Context(), username, password)
	}
	if !ok {
		realm := h.Realm
		if realm == "" {
			realm = DefaultRealm
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="`+realm+`", charset="UTF-8"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	// The answer is one device's and changes when the operator's
	// config does; nothing between the app and here may keep it.
	w.Header().Set("Cache-Control", "no-store")
	app := r.PathValue("app")
	if h.Settings == nil || app == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	doc, ok := h.Settings.SettingsFor(r.Context(), device, app)
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(doc)
}
