package inform

import "strings"

// ID returns the device's identifier: OUI-ProductClass-SerialNumber, or
// OUI-SerialNumber when ProductClass is empty. This is the user name
// TR-069 section 3.4.4 recommends a CPE present, so ProductClass and
// SerialNumber have every byte outside 0-9, A-Z, a-z and _ percent
// encoded, which also keeps "-" unambiguous as the separator. The OUI is
// used as reported.
func (d DeviceID) ID() string {
	if d.ProductClass == "" {
		return d.OUI + "-" + escapeIDField(d.SerialNumber)
	}
	return d.OUI + "-" + escapeIDField(d.ProductClass) + "-" + escapeIDField(d.SerialNumber)
}

func escapeIDField(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case '0' <= c && c <= '9', 'A' <= c && c <= 'Z', 'a' <= c && c <= 'z', c == '_':
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&0xF])
		}
	}
	return b.String()
}
