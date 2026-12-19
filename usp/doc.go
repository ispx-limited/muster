// Package usp is a TR-369 USP controller. Agents connect to it over a
// Message Transfer Protocol; Controller.Request sends one of them a
// request and waits for the response with the same message ID; what an
// agent sends on its own (a Notify) is reported as an event and, when
// the agent asks, acknowledged.
//
// There is no queue: a request goes to an agent whose transport is open,
// or fails with ErrNotConnected. Subscriptions are objects on the agent
// (Device.LocalAgent.Subscription.) created with an ordinary Add.
//
// A transport is a Link. The WebSocket MTP, served by WebSocketHandler,
// makes its own. A host that runs another transport, such as an MQTT
// client or a message bus carrying MQTT, makes one with Connect and
// hands it what the agent sends.
//
// The WebSocket MTP is served by WebSocketHandler, with the agent named
// by the eid query parameter and admitted by an AgentAuthenticator. A
// Record is accepted only when its from_id is the agent the transport
// admitted and its to_id is this controller.
package usp
