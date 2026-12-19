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
| `muster.cwmp.rpc.completed` | The device answered a request, with a response or a fault | `session_id`, `command_id`, `index`, `method`, `status`, `response` or `fault` |
| `muster.cwmp.command.expired` | A queued command passed its expiry without a session | `command_id` |
| `muster.cwmp.command.aborted` | The session ended before every request in a command was answered | `command_id`, `session_id`, `answered` |
| `muster.cwmp.transfer.completed` | The device sent `TransferComplete` or `AutonomousTransferComplete` | `session_id`, `command_key`, `autonomous`, `start_time`, `complete_time`, `fault` |
| `muster.cwmp.du_state_change.completed` | The device sent `DUStateChangeComplete` or its autonomous form | `session_id`, `command_key`, `autonomous`, `results` |
| `muster.cwmp.download.requested` | The device sent `RequestDownload` | `session_id`, `file_type`, `file_type_arg` |
| `muster.cwmp.connection_request.completed` | A connection request was attempted | `status`, `duration_ms`, `error` |
| `muster.cwmp.session.completed` | The session ended normally | `session_id`, `duration_ms`, `requests_sent`, `faults` |
| `muster.cwmp.session.failed` | The session ended any other way | `session_id`, `reason`, `detail` |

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
| `muster.usp.notify` | An agent sent a `Notify` | `endpoint_id`, `subscription_id`, `notification`, and one of `event`, `value_change`, `object_creation`, `object_deletion`, `operation_complete`, `on_board_request` |
| `muster.usp.response.unmatched` | A response arrived that matches no request muster is waiting on | `endpoint_id`, `msg_id`, `msg_type` |

The notification body is the USP message in the protobuf JSON mapping,
with the field names TR-369 gives them.

## Both protocols

| Type | When | `data` |
| --- | --- | --- |
| `muster.auth.failed` | A device was refused | `protocol`, `source_address`, `claimed_identity`, `reason` |
| `muster.api.request` | The API accepted a call that changes something | `actor`, `action`, `target`, `request_id` |

`muster.api.request` is the audit record. `actor` is the name of the API
token that made the call. It never carries a credential or a parameter
value.
