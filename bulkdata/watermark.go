package bulkdata

import (
	"context"
	"sync"
	"time"
)

// Watermark is the newest CollectionTime seen for one profile on one
// device.
//
// A device delivers a collection more than once whenever it retains a
// report it believes undelivered and the original also arrives late: a
// QoS 1 publish resent on reconnect or NotifRetry on a USP agent, and
// on TR-069 the NumberOfRetainedFailedReports buffer replayed after a
// collector outage. The same collection can arrive in several reports
// during one recovery.
//
// Value suppression downstream cannot catch a repeat that lands after a
// newer value, so the high-water mark is kept here and any collection at
// or below it is dropped. The cost is that a device whose clock steps
// backwards stays quiet until it passes the mark, which is the TR-157
// contract anyway: CollectionTime is monotonic within a profile.
type Watermark struct {
	mu     sync.Mutex
	newest map[string]time.Time
	// MaxKeys bounds the map: one entry per (device, profile) the fleet
	// has ever pushed from, reset wholesale past the bound. A reset only
	// means one recovery's repeats are stored once more, which is the
	// safe direction.
	MaxKeys int
	// ResetLog, when set, is called with the size the map reached.
	ResetLog func(n int)
}

// DefaultWatermarkKeys is the bound applied when MaxKeys is unset.
const DefaultWatermarkKeys = 1_000_000

// Advance reports whether t is newer than the mark for key and, when it
// is, moves the mark. A zero t (a report with no CollectionTime) is
// never a repeat: there is nothing to compare.
func (w *Watermark) Advance(key string, t time.Time) bool {
	if t.IsZero() {
		return true
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.newest == nil {
		w.newest = make(map[string]time.Time)
	}
	if prev, ok := w.newest[key]; ok && !t.After(prev) {
		return false
	}
	if _, known := w.newest[key]; !known && len(w.newest) >= w.limit() {
		n := len(w.newest)
		w.newest = make(map[string]time.Time)
		if w.ResetLog != nil {
			w.ResetLog(n)
		}
	}
	w.newest[key] = t
	return true
}

func (w *Watermark) limit() int {
	if w.MaxKeys <= 0 {
		return DefaultWatermarkKeys
	}
	return w.MaxKeys
}

// AdvanceAll is Advance for each time in order, with a rewind that puts
// the mark back where it was if nothing has moved it since: a caller
// that could not store the collections it was told were new rewinds,
// so the device's retransmission finds them new again.
func (w *Watermark) AdvanceAll(key string, times []time.Time) ([]bool, func()) {
	w.mu.Lock()
	prev, had := w.newest[key]
	w.mu.Unlock()
	fresh := make([]bool, len(times))
	for i, t := range times {
		fresh[i] = w.Advance(key, t)
	}
	w.mu.Lock()
	cur, moved := w.newest[key]
	w.mu.Unlock()
	return fresh, func() {
		if !moved || (had && cur.Equal(prev)) {
			return
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		if now, ok := w.newest[key]; !ok || !now.Equal(cur) {
			return
		}
		if had {
			w.newest[key] = prev
		} else {
			delete(w.newest, key)
		}
	}
}

// Marks remembers, per key, the newest collection already delivered, and
// is how a Handler drops a retransmission. AdvanceAll reports, for each
// time in order, whether it is newer than the mark and every earlier
// time that passed, and moves the mark past the newest; rewind puts the
// mark back for a caller that could not store what it was told was new,
// so the device's retransmission finds it new again.
//
// LocalMarks keeps the mark in this process, which is right for one
// instance. Instances that share a fleet behind one address share the
// mark, or a retransmission that lands on the other instance is stored
// a second time.
type Marks interface {
	AdvanceAll(ctx context.Context, key string, times []time.Time) (fresh []bool, rewind func())
}

// LocalMarks is Marks kept in this process.
type LocalMarks struct {
	Watermark
}

// AdvanceAll implements Marks.
func (l *LocalMarks) AdvanceAll(_ context.Context, key string, times []time.Time) ([]bool, func()) {
	return l.Watermark.AdvanceAll(key, times)
}
