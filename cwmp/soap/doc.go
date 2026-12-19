// Package soap reads and writes the SOAP 1.1 envelopes CWMP is carried
// in: the cwmp:ID header, the body's first element left as raw XML for
// the RPC layer to decode, and the faults both sides can send.
//
// Any CWMP namespace from cwmp-1-0 to cwmp-1-4 is accepted, and a reply
// is written in the namespace the device used.
package soap
