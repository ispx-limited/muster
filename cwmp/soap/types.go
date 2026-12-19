package soap

import "strings"

// NSXMLSchema is the XML Schema namespace URI.
const NSXMLSchema = "http://www.w3.org/2001/XMLSchema"

// NSXMLSchemaInstance is the XML Schema instance namespace URI.
const NSXMLSchemaInstance = "http://www.w3.org/2001/XMLSchema-instance"

// ResolveXSIType resolves an xsi:type QName value.
// The encoding/xml package resolves namespace prefixes for attributes with
// explicit namespace URIs, but xsi:type values are QNames in the attribute
// text, not namespace-qualified attributes themselves. We handle the common
// case where the prefix maps to the XML Schema namespace.
func ResolveXSIType(qname string) (namespace, local string) {
	parts := strings.SplitN(qname, ":", 2)
	if len(parts) == 2 {
		prefix := parts[0]
		local = parts[1]
		switch prefix {
		case "xsd", "xs":
			namespace = NSXMLSchema
		default:
			namespace = prefix
		}
		return namespace, local
	}
	return "", qname
}
