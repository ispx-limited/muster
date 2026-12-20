# Events

Everything a device tells muster, and everything muster does to a
device, is reported as an event. A caller that wants to know what
happened subscribes to events. Nothing else is stored.

## Envelope

The binary writes each event as a [CloudEvents 1.0](https://cloudevents.io)
JSON object. Each output uses the CloudEvents binding for its transport
where one exists.

```json
{
  "specversion": "1.0",
  "id": "01JFJ6Y2Q8T4M3W0R9K7ZC5VXA",
  "source": "muster/acs-1",
  "type": "muster.cwmp.inform",
  "subject": "00D09E-HG8245-48575443A1B2C3D4",
  "time": "2026-12-19T23:20:11.482Z",
  "datacontenttype": "application/json",
  "data": {}
}
```

| Field | Meaning |
| --- | --- |
| `id` | Unique per event. The same event written twice carries the same `id`, so a consumer can drop repeats. |
| `source` | `muster/` and the instance name from the config. |
| `type` | One of the types below. |
| `subject` | The device: a CWMP device ID or a USP Endpoint ID. Absent when no device is known, as on a failed authentication. |
| `time` | When muster observed it, UTC. |
| `data` | The payload for that type. |

A new field in `data` is not a breaking change. Removing or renaming one
is, and so is changing what a type means.

A library user receives the same events as Go values and no envelope.

## Outputs

- **NATS** publishes each event on a subject made from a template, by
  default `muster.events.{type}`, with the event `id` in the
  `Nats-Msg-Id` header so a JetStream stream drops a repeat.
- **Webhook** POSTs each event with `Content-Type:
  application/cloudevents+json`. With a `secret` set, the
  `Muster-Signature` header is `sha256=` and the HMAC-SHA256 of the body
  in hex. Any answer but a 2xx is a failure. Redirects are not followed.
- **The API's stream** (`GET /v1/events`) is live only.

## Delivery

Events are delivered at most once per output. An output that cannot keep
up drops its oldest events and counts them in
`muster_output_dropped_total`. A consumer that must not miss an event
uses an output with its own persistence, such as a NATS JetStream
stream, and sizes the buffer for the outage it wants to survive.

Events for one device are written in the order they happened. There is
no ordering across devices.

## CWMP

A CWMP device ID is `OUI-SerialNumber`, or `OUI-ProductClass-SerialNumber`
when the device reports a product class, with each part percent-encoded
as TR-069 describes for the device's user name.

| Type | When | `data` |
| --- | --- | --- |
| `muster.cwmp.session.started` | An Inform was accepted | `session_id`, `device`, `event_codes`, `source_address` |
| `muster.cwmp.inform` | Same moment, with the content | `session_id`, `device`, `event_codes`, `max_envelopes`, `current_time`, `retry_count`, `parameters` |
| `muster.cwmp.rpc.completed` | The device answered one RPC of a command | `session_id`, `command_id`, `index`, `method`, `status`, `response` or `fault` |
| `muster.cwmp.command.expired` | A queued command passed its expiry without a session | `command_id` |
| `muster.cwmp.command.aborted` | The session ended before every request in a command was answered | `command_id`, `session_id`, `answered` |
| `muster.cwmp.transfer.completed` | The device sent `TransferComplete` or `AutonomousTransferComplete` | `session_id`, `command_key`, `autonomous`, `start_time`, `complete_time`, `fault` |
| `muster.cwmp.du_state_change.completed` | The device sent `DUStateChangeComplete` or its autonomous form | `session_id`, `command_key`, `autonomous`, `results` |
| `muster.cwmp.download.requested` | The device sent `RequestDownload` | `session_id`, `file_type`, `file_type_args` |
| `muster.cwmp.connection_request.completed` | A connection request was attempted | `status`, `duration_ms`, `error` |
| `muster.cwmp.session.completed` | The session ended normally | `session_id`, `duration_ms`, `requests_sent`, `faults` |
| `muster.cwmp.request.rejected` | A request could not be read: SOAP that does not parse (`envelope`), an Inform that does not (`inform`), or an answer to an RPC that does not (`answer`) | `session_id` when there is one, `stage`, `reason` |
| `muster.cwmp.session.failed` | The session ended any other way | `session_id`, `duration_ms`, `requests_sent`, `faults`, `reason` |

`device` is `oui`, `serial_number`, `product_class` and `manufacturer`
as the Inform stated them. `parameters` is a list of `name`, `value`
and `type`, with the names exactly as the device sent them.

`command_key` is the value the caller put in the request that started
the transfer. muster passes it through untouched, which is how a caller
ties a `TransferComplete` hours later to the `Download` that caused it.

## USP

| Type | When | `data` |
| --- | --- | --- |
| `muster.usp.agent.connected` | An agent connected over WebSocket, or was first heard from over MQTT | `endpoint_id`, `transport`, `source_address` |
| `muster.usp.agent.disconnected` | A WebSocket agent's connection closed | `endpoint_id`, `transport`, `reason` |
| `muster.usp.notify` | An agent sent a `Notify` | `endpoint_id`, `msg_id`, `subscription_id`, `send_resp`, and one of `event`, `value_change`, `obj_creation`, `obj_deletion`, `oper_complete`, `on_board_req` |
| `muster.usp.response.unmatched` | A response arrived that matches no request muster is waiting on | `endpoint_id`, `msg_id`, `msg_type` |

Apart from `endpoint_id` and `msg_id`, the payload is the USP `Notify`
message in the protobuf JSON mapping, with the field names `usp-msg`
gives them.

## Bulk data

| Type | When | `data` |
| --- | --- | --- |
| `muster.bulkdata.report` | A device's report brought a collection muster had not delivered before | `device_id`, `device` (`oui`, `serial_number`), `collected_at`, `app`, `parameters` |

One event per collection: a device that retained reports while the
collector was away delivers several in one report. `parameters` are
`name` and `value` pairs, the raw paths the device reported and their
values as text. `collected_at` is the collection's own time, absent when
the profile reports none. `app` is set for a report posted to
`/bulkdata/<app>`. A collection delivered again is not published again.

## Both protocols

| Type | When | `data` |
| --- | --- | --- |
| `muster.auth.failed` | A device was refused | `protocol`, `source_address`, `claimed_identity`, `reason` |
| `muster.api.request` | The API accepted a call that changes something | `actor`, `action`, `target`, `request_id` |

`muster.api.request` is the audit record. `actor` is the name of the API
token that made the call. It never carries a credential or a parameter
value.
