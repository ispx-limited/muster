package endpoint

import (
	"strings"
	"testing"
)

func TestValidateEndpointID(t *testing.T) {
	fiftyCharInstance := "os::00256D-" + strings.Repeat("0", 43)

	for _, tc := range []struct {
		name  string
		in    string
		valid bool
	}{
		// One accepted form per R-ARC.2a scheme, the table's own example
		// where it gives one.
		{"oui with a 24-bit authority-id", "oui:00256D:my-unique-bbf-id-42", true},
		{"oui with a 28-bit authority-id", "oui:00256D1:instance", true},
		{"oui with a 36-bit authority-id", "oui:00256D123:instance", true},
		{"oui with lower-case hex", "oui:00256d:instance", true},
		{"cid", "cid:3AA3F8:my-unique-usp-id-42", true},
		{"pen", "pen:3561:my-unique-bbf-id-42", true},
		{"self without an authority-id", "self::my-Agent", true},
		{"self with an authority-id", "self:abc123:my-Agent", true},
		{"user without an authority-id", "user::someone", true},
		{"user with an authority-id", "user:ops_1:someone", true},
		{"os", "os::00256D-0123456789", true},
		{"ops", "ops::00256D-STB-0123456789", true},
		{"uuid", "uuid::f81d4fae-7dec-11d0-a765-00a0c91e6bf6", true},
		{"imei", "imei::990000862471854", true},
		{"proto", "proto::my-Agent", true},
		{"proto with an authority-id", "proto:lab-1:my-Agent", true},
		{"doc", "doc:tr369:example", true},
		{"fqdn", "fqdn::www.example.org", true},
		// R-ARC.5 and R-ARC.6.
		{"percent-encoded instance-id", "self::my%20Agent", true},
		{"instance-id of 50 characters", fiftyCharInstance, true},

		{"empty", "", false},
		{"no separator", "quickstart-bootstrap", false},
		{"one separator", "os:00256D-0123456789", false},
		{"unknown scheme", "foo::bar", false},
		{"upper-case scheme", "OS::00256D-0123456789", false},
		{"oui without an authority-id", "oui::00256D-0123456789", false},
		{"oui authority-id of 8 hex digits", "oui:00256D12:instance", false},
		{"oui authority-id not hex", "oui:00256G:instance", false},
		{"cid authority-id of 7 hex digits", "cid:3AA3F81:instance", false},
		{"cid without an authority-id", "cid::3AA3F8-instance", false},
		{"pen authority-id not decimal", "pen:35a1:instance", false},
		{"pen without an authority-id", "pen::123-instance-7", false},
		{"self authority-id of 7 characters", "self:abcdefg:my-Agent", false},
		{"user authority-id of 7 characters", "user:abcdefg:someone", false},
		{"doc authority-id with a reserved character", "doc:tr~69:example", false},
		{"proto authority-id with a dot", "proto:v1.2:my-Agent", false},
		{"os with an authority-id", "os:00256D:0123456789", false},
		{"ops with an authority-id", "ops:00256D:STB-0123456789", false},
		{"uuid with an authority-id", "uuid:x:f81d4fae-7dec-11d0-a765-00a0c91e6bf6", false},
		{"imei with an authority-id", "imei:x:990000862471854", false},
		{"fqdn with an authority-id", "fqdn:x:www.example.org", false},
		{"empty instance-id", "os::", false},
		{"instance-id of 51 characters", fiftyCharInstance + "0", false},
		{"colon in the instance-id", "oui:00256D:my:id", false},
		{"space in the instance-id", "self::my Agent", false},
		{"NATS wildcard in the instance-id", "self::my*Agent", false},
		{"tilde in the instance-id", "self::my~Agent", false},
		{"truncated percent-encoding", "self::my%2", false},
		{"percent-encoding that is not hex", "self::my%zzAgent", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(tc.in)
			if valid := err == nil; valid != tc.valid {
				t.Errorf("Validate(%q) = %v, want valid %v", tc.in, err, tc.valid)
			}
		})
	}
}
