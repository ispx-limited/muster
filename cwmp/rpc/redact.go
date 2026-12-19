package rpc

import (
	"regexp"
	"strings"
)

// DefaultRedactPatterns is the default set of glob patterns for sensitive parameter names.
var DefaultRedactPatterns = []string{
	"*Password*",
	"*Secret*",
	"*Key*",
}

var (
	redactNameRe  = regexp.MustCompile(`<Name>([^<]+)</Name>`)
	redactValueRe = regexp.MustCompile(`(<Value[^>]*>)[^<]*(</Value>)`)
)

// redactRegexps are compiled from glob patterns at init time.
var redactRegexps []*regexp.Regexp

func init() {
	redactRegexps = compilePatterns(DefaultRedactPatterns)
}

// SetRedactPatterns replaces the redaction patterns used by RedactXML.
func SetRedactPatterns(patterns []string) {
	redactRegexps = compilePatterns(patterns)
}

func compilePatterns(patterns []string) []*regexp.Regexp {
	regexps := make([]*regexp.Regexp, 0, len(patterns))
	for _, p := range patterns {
		// Convert glob to regex: escape dots, replace * with .*
		re := strings.ReplaceAll(regexp.QuoteMeta(p), `\*`, `.*`)
		compiled, err := regexp.Compile("(?i)" + re)
		if err != nil {
			continue
		}
		regexps = append(regexps, compiled)
	}
	return regexps
}

func isSensitive(name string) bool {
	for _, re := range redactRegexps {
		if re.MatchString(name) {
			return true
		}
	}
	return false
}

// RedactXML redacts sensitive parameter values in a SOAP XML string for logging.
// It replaces the content of <Value> elements that follow sensitive <Name> elements
// with [REDACTED]. The original XML is not modified; this returns a new string.
//
// This is a best-effort string-based redaction for log output, not a full XML parser.
func RedactXML(xmlStr string) string {
	// Simple approach: find <Name>...</Name> followed eventually by <Value...>...</Value>
	// within ParameterValueStruct blocks.
	result := xmlStr

	// Find all ParameterValueStruct-like patterns and redact sensitive ones.
	matches := redactNameRe.FindAllStringSubmatchIndex(result, -1)

	// Process in reverse order to preserve offsets.
	for i := len(matches) - 1; i >= 0; i-- {
		m := matches[i]
		paramName := result[m[2]:m[3]]
		if !isSensitive(paramName) {
			continue
		}
		// Find the next <Value...>...</Value> after this Name.
		afterName := result[m[1]:]
		valueLoc := redactValueRe.FindStringSubmatchIndex(afterName)
		if valueLoc == nil {
			continue
		}
		// Replace the value content.
		absStart := m[1] + valueLoc[2]
		absEnd := m[1] + valueLoc[4]
		result = result[:absStart] + "[REDACTED]" + result[absEnd:]
	}

	return result
}
