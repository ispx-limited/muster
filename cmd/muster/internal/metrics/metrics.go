// Package metrics serves the binary's counters in the Prometheus text
// format. They are few enough to write by hand.
package metrics

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"sync/atomic"
	"time"

	"github.com/ispx-limited/muster/cmd/muster/internal/events"
	"github.com/ispx-limited/muster/cwmp"
)

// CWMP counts what the session engine does. It implements cwmp.Metrics.
type CWMP struct {
	informsShed      atomic.Uint64
	informsAdmitted  atomic.Uint64
	sessionsDone     atomic.Uint64
	sessionsFailed   atomic.Uint64
	sessionsTimedOut atomic.Uint64
	sessionMillis    atomic.Uint64
}

// InformShed implements cwmp.Metrics.
func (m *CWMP) InformShed() { m.informsShed.Add(1) }

// InformHeld implements cwmp.Metrics.
func (m *CWMP) InformHeld(time.Duration) { m.informsAdmitted.Add(1) }

// SessionEnded implements cwmp.Metrics.
func (m *CWMP) SessionEnded(d time.Duration, err error) {
	m.sessionMillis.Add(uint64(d.Milliseconds()))
	switch {
	case err == nil:
		m.sessionsDone.Add(1)
	case errors.Is(err, cwmp.ErrCPETimeout), errors.Is(err, cwmp.ErrHoldTimeout), errors.Is(err, cwmp.ErrSessionTimeout):
		m.sessionsTimedOut.Add(1)
	default:
		m.sessionsFailed.Add(1)
	}
}

// Gauges are read when scraped.
type Gauges struct {
	CWMPSessions func() int
	USPAgents    func() int
}

// Handler serves /metrics.
func Handler(c *CWMP, g Gauges, bus *events.Bus) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		counter(w, "muster_cwmp_informs_admitted_total", "Informs admitted.", c.informsAdmitted.Load())
		counter(w, "muster_cwmp_informs_shed_total", "Informs refused for capacity.", c.informsShed.Load())
		fmt.Fprintf(w, "# HELP muster_cwmp_sessions_total Sessions ended, by outcome.\n# TYPE muster_cwmp_sessions_total counter\n")
		fmt.Fprintf(w, "muster_cwmp_sessions_total{outcome=\"completed\"} %d\n", c.sessionsDone.Load())
		fmt.Fprintf(w, "muster_cwmp_sessions_total{outcome=\"timeout\"} %d\n", c.sessionsTimedOut.Load())
		fmt.Fprintf(w, "muster_cwmp_sessions_total{outcome=\"failed\"} %d\n", c.sessionsFailed.Load())
		counter(w, "muster_cwmp_session_seconds_total", "Time spent in sessions, summed.", c.sessionMillis.Load()/1000)
		if g.CWMPSessions != nil {
			gauge(w, "muster_cwmp_sessions_open", "Sessions open now.", g.CWMPSessions())
		}
		if g.USPAgents != nil {
			gauge(w, "muster_usp_agents_connected", "USP agents with an open transport.", g.USPAgents())
		}

		stats := bus.OutputStats()
		names := make([]string, 0, len(stats))
		for n := range stats {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, family := range []struct {
			name, help string
			get        func(*events.Stats) uint64
		}{
			{"muster_output_sent_total", "Events an output delivered.", func(s *events.Stats) uint64 { return s.Sent.Load() }},
			{"muster_output_failed_total", "Events an output could not deliver.", func(s *events.Stats) uint64 { return s.Failed.Load() }},
			{"muster_output_dropped_total", "Events dropped because an output fell behind.", func(s *events.Stats) uint64 { return s.Dropped.Load() }},
		} {
			fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s counter\n", family.name, family.help, family.name)
			for _, n := range names {
				fmt.Fprintf(w, "%s{output=%q} %d\n", family.name, n, family.get(stats[n]))
			}
		}
	})
}

func counter(w io.Writer, name, help string, v uint64) {
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s counter\n%s %d\n", name, help, name, name, v)
}

func gauge(w io.Writer, name, help string, v int) {
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s gauge\n%s %d\n", name, help, name, name, v)
}
