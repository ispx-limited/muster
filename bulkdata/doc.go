// Package bulkdata receives TR-157 Annex A bulk data reports: the JSON
// document a CWMP device's Bulk Data profile POSTs over HTTP, and the
// same document a USP agent carries as the Data argument of an Event
// Notify.
//
// Decode turns a report into collections of raw parameter paths and
// values, whichever of the NameValuePair and ObjectHierarchy formats the
// device used. Handler is the HTTP collector: it identifies the device
// by the credential it presents and nothing else, bounds what one device
// and the fleet together can make it do, drops collections it has
// already delivered, and hands the rest to a Sink. Mirror forwards a
// copy of each accepted report to another collector, such as an
// analytics service the devices cannot reach themselves.
//
// Recognition is structural, by the document's shape, never by an event
// name or an object path: a vendor root carrying the same report decodes
// the same way.
//
// The collector is its own listener, outside any CWMP session, and two
// things follow from that.
//
//   - Its own failure domain. A device holds failed reports in its
//     NumberOfRetainedFailedReports buffer and delivers the backlog when
//     the collector returns, so an outage is followed by a burst rather
//     than by silence. Admission control is therefore not optional, and
//     it must not be able to take a CWMP endpoint down with it.
//   - Its own identity. There is no session to inherit a device from.
//
// Identity rests on the credential, never on the request. A credential
// is issued per device and written to Profile.{i}.HTTP.Username and
// .Password when the profile is provisioned. Nothing in the request line
// is evidence: TR-157 lets a profile put OUI, ProductClass and
// SerialNumber in the query string through RequestURIParameter, and
// those are a hint for a person reading logs, never proof. A report
// whose credential does not resolve to a device is rejected, not matched
// against whatever it claims to be.
//
// Authentication is an interface with a deny-everything default, so a
// collector wired up without a credential store rejects every report
// rather than accepting anonymous ones.
package bulkdata
