package usp

import "testing"

func TestMQTTParse(t *testing.T) {
	tr := &MQTT[string]{prefix: "usp/v1/controller/"}
	cases := []struct {
		topic, eid, reply string
		ok                bool
	}{
		{"usp/v1/controller/os::00259E-A", "os::00259E-A", "", true},
		{"usp/v1/controller/os::00259E-A/reply-to=usp%2Fv1%2Fagent%2Fos::00259E-A", "os::00259E-A", "usp/v1/agent/os::00259E-A", true},
		{"usp/v1/controller/not-an-endpoint", "", "", false},
		{"other/os::00259E-A", "", "", false},
	}
	for _, tc := range cases {
		eid, reply, ok := tr.parse(tc.topic)
		if eid != tc.eid || reply != tc.reply || ok != tc.ok {
			t.Errorf("%s: %q %q %v", tc.topic, eid, reply, ok)
		}
	}
}
