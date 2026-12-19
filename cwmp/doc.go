// Package cwmp is a TR-069 ACS session engine. Handler is the
// http.Handler at the ACS URL: it admits and authenticates the Inform,
// answers it, acknowledges what the CPE sends on its own, and then hands
// the session to a Driver, which sends RPCs with Session.Do until it has
// nothing more to send.
//
// What to send, and what to make of the answers, is the Driver's. The
// engine keeps no state beyond the open sessions, in memory. A session
// lives in the process that holds its HTTP exchange; with more than one
// instance, a load balancer keeps a session on one of them by its cookie.
//
// One CWMP session is a run of HTTP requests from the CPE. Each RPC the
// driver sends goes back as the response to the CPE's last request, and
// the CPE's next request carries the answer. While the driver decides
// what to send next, the CPE's request is held open, for at most
// Config.HoldTimeout.
package cwmp
