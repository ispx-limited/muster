package bulkdata

import (
	"log/slog"
)

// Observer hears what a Handler and its Mirror do, for a host's logs and
// metrics. Each method is called from a request's own goroutine or the
// mirror's sender and must not block. Embed NopObserver to implement
// only some of it.
type Observer interface {
	// Rejected: a report presented a credential that resolved to no
	// device, and was answered 401.
	Rejected(username string)
	// PublishFailed: an accepted report's collections could not be
	// handed to the Sink. The device was answered 503 and delivers the
	// report again.
	PublishFailed(d Device, err error)
	// Mirrored: the mirror is done with one report. outcome is sent,
	// refused (the mirror answered status, not 2xx), failed (no answer
	// in time, err) or dropped (the queue was full).
	Mirrored(outcome string, status int, err error)
	// MirrorQueue: the mirror's queue now holds this many bytes.
	MirrorQueue(bytes int)
}

// NopObserver ignores everything.
type NopObserver struct{}

// Rejected implements Observer.
func (NopObserver) Rejected(string) {}

// PublishFailed implements Observer.
func (NopObserver) PublishFailed(Device, error) {}

// Mirrored implements Observer.
func (NopObserver) Mirrored(string, int, error) {}

// MirrorQueue implements Observer.
func (NopObserver) MirrorQueue(int) {}

// logObserver is the Observer used when none is given.
type logObserver struct{ log *slog.Logger }

func (o logObserver) Rejected(username string) {
	o.log.Warn("bulkdata: report rejected, credential did not resolve to a device", "username", username)
}

func (o logObserver) PublishFailed(d Device, err error) {
	o.log.Error("bulkdata: report accepted but could not be handed on", "device_id", d.ID, "err", err)
}

func (o logObserver) Mirrored(outcome string, status int, err error) {
	switch outcome {
	case "refused":
		o.log.Debug("bulkdata mirror: report refused", "status", status)
	case "failed":
		o.log.Debug("bulkdata mirror: send failed", "err", err)
	}
}

func (logObserver) MirrorQueue(int) {}

func logger(l *slog.Logger) *slog.Logger {
	if l == nil {
		return slog.New(slog.DiscardHandler)
	}
	return l
}
