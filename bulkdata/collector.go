package bulkdata

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"log/slog"

	"golang.org/x/time/rate"
)

// Device is the sender a credential resolved to.
type Device struct {
	// ID is the host's own identifier for the device. It keys the
	// per-device admission rate and the mark of what was delivered.
	ID           string
	OUI          string
	SerialNumber string
}

// Authenticator resolves the credential a report presents. It returns
// false for anything it cannot resolve; there is no partial success and
// no fallback to the request URI.
type Authenticator interface {
	Authenticate(ctx context.Context, username, password string) (Device, bool)
}

// DenyAll is the default Authenticator. A collector with no credential
// store rejects every report rather than accepting anonymous ones.
type DenyAll struct{}

// Authenticate always refuses.
func (DenyAll) Authenticate(context.Context, string, string) (Device, bool) {
	return Device{}, false
}

// Sink receives the collections of one accepted report. app is the last
// segment of /bulkdata/<app> for an app's report, empty for a device's
// own profile. Implementations publish the collections onward; returning
// an error makes the collector answer 503 so the device retains the
// report and delivers it again.
type Sink[P any] interface {
	Publish(ctx context.Context, d Device, app string, entries []Entry[P]) error
}

// Limits bound what one device, and the fleet together, can make the
// collector do.
type Limits struct {
	// MaxBodyBytes caps one report. Read before anything is parsed.
	MaxBodyBytes int64
	// ReportsPerMinute is the per-device admission rate.
	ReportsPerMinute int
	// BurstReports is how much of a retained backlog a device may
	// deliver at once before the rate applies.
	BurstReports int
	// EntriesPerReport caps the collections kept from one report, newest
	// first, because a long outage produces a long backlog.
	EntriesPerReport int
	// ParamsPerCollection caps the parameters kept from one collection.
	ParamsPerCollection int
	// MaxInFlight bounds concurrent report handling. Past it the
	// collector sheds load with 503 rather than queueing without limit,
	// which is what keeps a delivery burst from becoming memory
	// pressure.
	MaxInFlight int
}

// Defaults sized for the burst a fleet produces when the collector
// returns after an outage, not for steady state.
const (
	defaultMaxBodyBytes        = 4 << 20
	defaultReportsPerMinute    = 30
	defaultBurstReports        = 10
	defaultEntriesPerReport    = 100
	defaultParamsPerCollection = 5000
	defaultMaxInFlight         = 256
)

func (l Limits) withDefaults() Limits {
	if l.MaxBodyBytes <= 0 {
		l.MaxBodyBytes = defaultMaxBodyBytes
	}
	if l.ReportsPerMinute <= 0 {
		l.ReportsPerMinute = defaultReportsPerMinute
	}
	if l.BurstReports <= 0 {
		l.BurstReports = defaultBurstReports
	}
	if l.EntriesPerReport <= 0 {
		l.EntriesPerReport = defaultEntriesPerReport
	}
	if l.ParamsPerCollection <= 0 {
		l.ParamsPerCollection = defaultParamsPerCollection
	}
	if l.MaxInFlight <= 0 {
		l.MaxInFlight = defaultMaxInFlight
	}
	return l
}

// Handler serves the collector endpoint. P is the parameter type the
// Sink takes: Parameter, or a host's own made by NewParameter.
type Handler[P any] struct {
	Auth   Authenticator
	Sink   Sink[P]
	Limits Limits

	// NewParameter and PathOf make and read a P; see Decode. Both may be
	// left nil when P is Parameter.
	NewParameter func(path, value string) P
	PathOf       func(*P) string

	// Realm is the Basic auth realm offered on a challenge. Default
	// "muster-bulkdata".
	Realm string

	// Mirror, when set, is offered a copy of every report accepted with
	// a new collection in it. It cannot slow or fail ingestion.
	Mirror *Mirror

	// Marks is where collections already delivered are remembered. Nil
	// keeps them in this process.
	Marks Marks

	// Observer hears rejections and failed hand-offs. Nil logs them to
	// Logger.
	Observer Observer
	Logger   *slog.Logger

	once     sync.Once
	limits   Limits
	inFlight chan struct{}
	marks    Marks
	observer Observer

	limiterMu sync.Mutex
	limiters  map[string]*rate.Limiter
}

func (h *Handler[P]) init() {
	h.once.Do(func() {
		h.limits = h.Limits.withDefaults()
		h.inFlight = make(chan struct{}, h.limits.MaxInFlight)
		h.limiters = make(map[string]*rate.Limiter)
		h.marks = h.Marks
		if h.marks == nil {
			h.marks = &LocalMarks{}
		}
		h.observer = h.Observer
		if h.observer == nil {
			h.observer = logObserver{logger(h.Logger)}
		}
		if h.Auth == nil {
			h.Auth = DenyAll{}
		}
		if h.Realm == "" {
			h.Realm = DefaultRealm
		}
		if h.NewParameter == nil {
			h.NewParameter, _ = any(NewParameter).(func(string, string) P)
		}
		if h.PathOf == nil {
			h.PathOf, _ = any(PathOf).(func(*P) string)
		}
	})
}

// DefaultRealm is the Basic auth realm a Handler offers unless told
// otherwise.
const DefaultRealm = "muster-bulkdata"

// ServeHTTP implements http.Handler.
func (h *Handler[P]) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.init()

	// TR-157 lets a device use POST or PUT. A profile written for this
	// collector selects POST, and anything else is not a report.
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	username, password, ok := r.BasicAuth()
	if !ok {
		h.challenge(w)
		return
	}
	device, ok := h.Auth.Authenticate(r.Context(), username, password)
	if !ok {
		// Deliberately the same answer as a missing credential, and
		// deliberately no detail: a collector that distinguishes "no
		// such user" from "wrong password" enumerates its own fleet.
		h.observer.Rejected(username)
		h.challenge(w)
		return
	}

	select {
	case h.inFlight <- struct{}{}:
		defer func() { <-h.inFlight }()
	default:
		// Shed rather than queue. The device retains the report and
		// delivers it again, which is the behaviour the buffer exists
		// for.
		http.Error(w, "collector busy", http.StatusServiceUnavailable)
		return
	}

	if !h.limiter(device).Allow() {
		http.Error(w, "too many reports", http.StatusTooManyRequests)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, h.limits.MaxBodyBytes))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "report too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "could not read report", http.StatusBadRequest)
		return
	}

	entries, ok := Decode(string(body), h.limits.ParamsPerCollection, h.NewParameter, h.PathOf)
	if !ok {
		http.Error(w, "not a bulk data report", http.StatusBadRequest)
		return
	}

	if len(entries) > h.limits.EntriesPerReport {
		entries = entries[len(entries)-h.limits.EntriesPerReport:]
	}

	// The profile a report came from is not carried in the document, so
	// collections are deduplicated per device. A device delivering two
	// profiles whose collections share a timestamp is the cost, and a
	// repeated backlog after an outage is what this prevents.
	profileKey := device.ID
	withParams := entries[:0]
	times := make([]time.Time, 0, len(entries))
	for _, e := range entries {
		if len(e.Params) == 0 {
			continue
		}
		withParams = append(withParams, e)
		times = append(times, e.CollectedAt)
	}
	fresh, rewind := h.marks.AdvanceAll(r.Context(), profileKey, times)
	kept := withParams[:0]
	for i, e := range withParams {
		if fresh[i] {
			kept = append(kept, e)
		}
	}

	if len(kept) > 0 {
		if err := h.Sink.Publish(r.Context(), device, r.PathValue("app"), kept); err != nil {
			// The mark moved past these collections before the publish;
			// put it back, or the device's retry would be taken for a
			// repeat and the report lost after all.
			rewind()
			// The device keeps the report and tries again; answering
			// anything in the 2xx range here would lose it.
			h.observer.PublishFailed(device, err)
			http.Error(w, "could not accept report", http.StatusServiceUnavailable)
			return
		}
		// Only once the Sink has it, and only a report that brought
		// something new: a retransmitted backlog is not mirrored twice.
		if app := r.PathValue("app"); h.Mirror != nil && h.Mirror.Wants(app) {
			h.Mirror.Offer(body, device, app, r.Header.Get("Content-Type"))
		}
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler[P]) challenge(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Basic realm="`+h.Realm+`", charset="UTF-8"`)
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

// maxLimiterKeys bounds the per-device limiter map. One entry per
// device that has ever delivered is a slow leak at fleet size, and
// dropping them wholesale only costs each device one fresh burst
// allowance, which is the safe direction.
const maxLimiterKeys = 250_000

func (h *Handler[P]) limiter(d Device) *rate.Limiter {
	key := d.ID
	h.limiterMu.Lock()
	defer h.limiterMu.Unlock()
	l, ok := h.limiters[key]
	if ok {
		return l
	}
	if len(h.limiters) >= maxLimiterKeys {
		h.limiters = make(map[string]*rate.Limiter, maxLimiterKeys)
	}
	l = rate.NewLimiter(rate.Limit(float64(h.limits.ReportsPerMinute)/60.0), h.limits.BurstReports)
	h.limiters[key] = l
	return l
}
