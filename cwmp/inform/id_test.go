package inform

import "testing"

func TestDeviceIDID(t *testing.T) {
	cases := []struct {
		name string
		in   DeviceID
		want string
	}{
		{"with product class", DeviceID{OUI: "00259E", ProductClass: "HG8245", SerialNumber: "48575443A1B2"}, "00259E-HG8245-48575443A1B2"},
		{"without product class", DeviceID{OUI: "00259E", SerialNumber: "ABC123"}, "00259E-ABC123"},
		{"separator in a field", DeviceID{OUI: "00259E", ProductClass: "F@ST-5655", SerialNumber: "S/N 1"}, "00259E-F%40ST%2D5655-S%2FN%201"},
		{"underscore kept", DeviceID{OUI: "00259E", SerialNumber: "AB_12"}, "00259E-AB_12"},
		{"multibyte", DeviceID{OUI: "00259E", SerialNumber: "é"}, "00259E-%C3%A9"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.in.ID(); got != tc.want {
				t.Errorf("ID() = %q, want %q", got, tc.want)
			}
		})
	}
}
