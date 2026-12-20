package events

import (
	"time"

	"github.com/ispx-limited/muster/bulkdata"
)

// BulkParameter is one parameter of a bulk data collection as its event
// carries it, the same shape as an Inform's parameters without a type: a
// report's values are text.
type BulkParameter struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// NewBulkParameter and BulkParameterPath make and read a BulkParameter,
// for bulkdata.Decode.
func NewBulkParameter(path, value string) BulkParameter {
	return BulkParameter{Name: path, Value: value}
}

// BulkParameterPath is a BulkParameter's path.
func BulkParameterPath(p *BulkParameter) string { return p.Name }

// BulkData publishes one muster.bulkdata.report per collection of an
// accepted report. app is the last segment of /bulkdata/<app>, empty for
// a device's own profile.
func BulkData(b *Bus, d bulkdata.Device, app string, entries []bulkdata.Entry[BulkParameter]) {
	for _, e := range entries {
		data := map[string]any{
			"device_id":  d.ID,
			"device":     device{OUI: d.OUI, SerialNumber: d.SerialNumber},
			"parameters": e.Params,
		}
		if !e.CollectedAt.IsZero() {
			data["collected_at"] = e.CollectedAt.UTC().Format(time.RFC3339Nano)
		}
		if app != "" {
			data["app"] = app
		}
		b.Publish("muster.bulkdata.report", d.ID, data)
	}
}
