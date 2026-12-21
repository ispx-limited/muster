package bulkdata

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Parameter is one sampled parameter: its raw path as the device named it
// and its value as text.
type Parameter struct {
	Path  string `json:"path"`
	Value string `json:"value"`
}

// NewParameter makes a Parameter, for Decode.
func NewParameter(path, value string) Parameter { return Parameter{Path: path, Value: value} }

// PathOf is a Parameter's path, for Decode.
func PathOf(p *Parameter) string { return p.Path }

// Entry is one collection out of a report.
type Entry[P any] struct {
	// CollectedAt is the collection's CollectionTime; zero when the
	// profile reports with ReportTimestamp None, which leaves the
	// consumer to stamp it.
	CollectedAt time.Time
	// Params are the collection's parameters, sorted by path.
	Params []P
}

// Decode parses a JSON report into entries of the caller's own parameter
// type: mk makes one from a path and its value, and path reads the path
// back for the sort. Use NewParameter and PathOf for Parameter. The
// second result is false when the text is not a report at all; a report
// with no decodable samples is still a report, returned with empty
// entries.
//
// maxParams bounds the parameters kept per collection. A report is
// decoded in memory, so a runaway profile or a spoofed sender must not
// be able to turn one document into unbounded work.
func Decode[P any](data string, maxParams int, mk func(path, value string) P, path func(*P) string) ([]Entry[P], bool) {
	// An ARRIS NVG578LX ends its report with a NUL, the C string's
	// terminator counted into Content-Length, and a JSON decoder refuses
	// anything after the document. NULs are trimmed like whitespace.
	trimmed := strings.Trim(data, " \t\r\n\x00")
	if !strings.HasPrefix(trimmed, "{") {
		return nil, false
	}
	var report struct {
		Report []map[string]json.RawMessage `json:"Report"`
	}
	if err := json.Unmarshal([]byte(trimmed), &report); err != nil {
		// An Arcadyan VRV9517 ends every object and array with a comma,
		// which a JSON decoder refuses. A report that is otherwise JSON is
		// read without them.
		if json.Unmarshal([]byte(dropTrailingCommas(trimmed)), &report) != nil {
			return nil, false
		}
	}
	if report.Report == nil {
		return nil, false
	}
	entries := make([]Entry[P], 0, len(report.Report))
	for _, raw := range report.Report {
		entry := Entry[P]{}
		for key, value := range raw {
			// CollectionTime is the data model's name; an Arcadyan VRV9517
			// names it after the setting, ReportTimestamp.
			if key == "CollectionTime" || key == "ReportTimestamp" {
				entry.CollectedAt = ParseCollectionTime(value)
				continue
			}
			flattenValue(key, value, mk, &entry.Params)
		}
		ps := entry.Params
		sort.Slice(ps, func(i, j int) bool { return path(&ps[i]) < path(&ps[j]) })
		if len(entry.Params) > maxParams {
			entry.Params = entry.Params[:maxParams]
		}
		entries = append(entries, entry)
	}
	return entries, true
}

// ParseCollectionTime reads a Unix-Epoch number or an ISO-8601 string,
// the two ReportTimestamp spellings the data model defines. Anything
// else is a zero time, which the caller replaces with now.
func ParseCollectionTime(raw json.RawMessage) time.Time {
	var epoch float64
	if err := json.Unmarshal(raw, &epoch); err == nil {
		if epoch <= 0 {
			return time.Time{}
		}
		sec, frac := int64(epoch), epoch-float64(int64(epoch))
		return time.Unix(sec, int64(frac*1e9)).UTC()
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		if t, err := time.Parse(time.RFC3339, text); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// flattenValue turns one report member into parameters. A scalar under a
// path-shaped key is one (NameValuePair); an object is descended with
// its keys joined by "." (ObjectHierarchy), so
// {"Device":{"WiFi":{"Radio":{"1":{"Stats":{"BytesSent":"5"}}}}}} is
// Device.WiFi.Radio.1.Stats.BytesSent=5. Arrays have no place in a data
// model path and are skipped.
func flattenValue[P any](key string, raw json.RawMessage, mk func(path, value string) P, out *[]P) {
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "{") {
		var nested map[string]json.RawMessage
		if err := json.Unmarshal(raw, &nested); err != nil {
			return
		}
		for k, v := range nested {
			if k == "" {
				continue
			}
			flattenValue(key+"."+k, v, mk, out)
		}
		return
	}
	if strings.HasPrefix(trimmed, "[") {
		return
	}
	if !LooksLikeParameterPath(key) {
		return
	}
	*out = append(*out, mk(key, ScalarText(raw)))
}

// ScalarText renders a JSON scalar as the string the data model would
// carry: strings unquoted, numbers and booleans as written, null empty.
func ScalarText(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	text := strings.TrimSpace(string(raw))
	if text == "null" {
		return ""
	}
	if f, err := strconv.ParseFloat(text, 64); err == nil && f == float64(int64(f)) {
		return strconv.FormatInt(int64(f), 10)
	}
	return text
}

// LooksLikeParameterPath rejects the keys a report carries that are not
// addressable parameters, so a malformed or padded document cannot
// invent rows.
func LooksLikeParameterPath(s string) bool {
	if s == "" || !strings.Contains(s, ".") || strings.HasSuffix(s, ".") {
		return false
	}
	return !strings.ContainsAny(s, " \t\r\n")
}

// dropTrailingCommas removes each comma that has only whitespace between
// it and a closing brace or bracket, outside strings.
func dropTrailingCommas(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inString, escaped := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			b.WriteByte(c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
		}
		if c == ',' {
			j := i + 1
			for j < len(s) && strings.IndexByte(" \t\r\n", s[j]) >= 0 {
				j++
			}
			if j < len(s) && (s[j] == '}' || s[j] == ']') {
				continue
			}
		}
		b.WriteByte(c)
	}
	return b.String()
}
