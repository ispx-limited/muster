package endpoint

import (
	"errors"
	"fmt"
	"strings"
)

// maxInstanceIDLength is R-ARC.6's bound, counted over the instance-id as
// written, so a percent-encoded octet counts as three characters.
const maxInstanceIDLength = 50

// Validate reports whether endpointID is a TR-369 Endpoint ID
// (section 2.2): authority-scheme ":" [authority-id] ":" instance-id, with
// the authority-id its scheme requires (R-ARC.2a) and an instance-id of
// unreserved or percent-encoded characters (R-ARC.5), at most 50 long
// (R-ARC.6). That character set admits no NATS wildcard or whitespace, so
// a valid Endpoint ID is also a literal NATS subject suffix.
//
// Schemes match in lower case only, as TR-369 writes them and as the rest
// of the USP path compares them. The instance-id formats os, ops, uuid,
// imei and fqdn prescribe are not checked beyond R-ARC.5 and R-ARC.6.
func Validate(endpointID string) error {
	scheme, rest, ok := strings.Cut(endpointID, ":")
	authorityID, instanceID, found := strings.Cut(rest, ":")
	if !ok || !found {
		return fmt.Errorf("endpoint ID %q is not authority-scheme:[authority-id]:instance-id", endpointID)
	}
	if err := validateAuthorityID(scheme, authorityID); err != nil {
		return fmt.Errorf("endpoint ID %q: %w", endpointID, err)
	}
	if err := validateInstanceID(instanceID); err != nil {
		return fmt.Errorf("endpoint ID %q: %w", endpointID, err)
	}
	return nil
}

// validateAuthorityID applies the R-ARC.2a table. Its "non-reserved
// characters" are read as R-ARC.5's unreserved set, which is why proto
// has to exclude "." separately.
func validateAuthorityID(scheme, id string) error {
	switch scheme {
	case "oui":
		if (len(id) != 6 && len(id) != 7 && len(id) != 9) || !isHex(id) {
			return errors.New("oui authority-id must be 6, 7 or 9 hex digits")
		}
	case "cid":
		if len(id) != 6 || !isHex(id) {
			return errors.New("cid authority-id must be 6 hex digits")
		}
	case "pen":
		if id == "" || strings.Trim(id, "0123456789") != "" {
			return errors.New("pen authority-id must be a decimal number")
		}
	case "self", "user", "doc":
		if len(id) > 6 || !isUnreserved(id) {
			return fmt.Errorf("%s authority-id must be at most 6 unreserved characters", scheme)
		}
	case "proto":
		if len(id) > 6 || !isUnreserved(id) || strings.Contains(id, ".") {
			return errors.New(`proto authority-id must be at most 6 unreserved characters other than "."`)
		}
	case "os", "ops", "uuid", "imei", "fqdn":
		if id != "" {
			return fmt.Errorf("%s authority-id must be empty", scheme)
		}
	default:
		return fmt.Errorf("unknown authority-scheme %q", scheme)
	}
	return nil
}

func validateInstanceID(id string) error {
	if id == "" {
		return errors.New("instance-id is empty")
	}
	if len(id) > maxInstanceIDLength {
		return fmt.Errorf("instance-id is %d characters, more than %d", len(id), maxInstanceIDLength)
	}
	for i := 0; i < len(id); i++ {
		switch {
		case isUnreservedByte(id[i]):
		case id[i] == '%' && i+2 < len(id) && isHex(id[i+1:i+3]):
			i += 2
		default:
			return fmt.Errorf("instance-id has %q at offset %d, which is neither unreserved nor percent-encoded", id[i], i)
		}
	}
	return nil
}

func isUnreserved(s string) bool {
	for i := 0; i < len(s); i++ {
		if !isUnreservedByte(s[i]) {
			return false
		}
	}
	return true
}

func isUnreservedByte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	default:
		return c == '-' || c == '.' || c == '_'
	}
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
		case c >= 'a' && c <= 'f':
		case c >= 'A' && c <= 'F':
		default:
			return false
		}
	}
	return true
}
