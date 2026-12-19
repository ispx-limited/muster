// Package rpc writes the RPCs an ACS sends to a CPE and reads the CPE's
// responses, and reads the RPCs a CPE sends to the ACS on its own
// (TransferComplete, DUStateChangeComplete, RequestDownload) and writes
// their responses.
//
// Each RPC has a request type named as TR-069 names it, a Marshal
// function that returns the whole SOAP envelope, and a Parse function
// that takes the inner XML of the response element as soap.Parse
// returns it. The JSON tags on the types are the argument names in
// snake case, which is also the shape muster's API takes.
//
// Parameter paths are written as given. Nothing here knows a data
// model, and a value is sent with the xsi:type the caller supplies.
package rpc
