package mqtt

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Control packet types, MQTT 3.1.1 section 2.2.1.
const (
	typeConnect     byte = 1
	typeConnack     byte = 2
	typePublish     byte = 3
	typePuback      byte = 4
	typePubrec      byte = 5
	typePubrel      byte = 6
	typePubcomp     byte = 7
	typeSubscribe   byte = 8
	typeSuback      byte = 9
	typeUnsuback    byte = 11
	typePingreq     byte = 12
	typePingresp    byte = 13
	typeDisconnect  byte = 14
	maxRemainingLen      = 268435455
)

// packet is one control packet as read: its type, the four flag bits of
// the fixed header, and the rest of it.
type packet struct {
	kind  byte
	flags byte
	body  []byte
}

// readPacket reads one control packet. A packet longer than limit is an
// error, read no further: the connection is closed after it.
func readPacket(r *bufio.Reader, limit int) (packet, error) {
	b, err := r.ReadByte()
	if err != nil {
		return packet{}, err
	}
	n, err := readLength(r)
	if err != nil {
		return packet{}, err
	}
	if n > limit {
		return packet{}, fmt.Errorf("mqtt: packet of %d bytes is over the limit of %d", n, limit)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return packet{}, err
	}
	return packet{kind: b >> 4, flags: b & 0x0f, body: body}, nil
}

// readLength reads the remaining length, a variable byte integer of at
// most four bytes (section 2.2.3).
func readLength(r io.ByteReader) (int, error) {
	n, shift := 0, 0
	for i := 0; i < 4; i++ {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		n |= int(b&0x7f) << shift
		if b&0x80 == 0 {
			return n, nil
		}
		shift += 7
	}
	return 0, errors.New("mqtt: malformed remaining length")
}

func appendLength(b []byte, n int) []byte {
	for {
		d := byte(n % 128)
		n /= 128
		if n > 0 {
			d |= 0x80
		}
		b = append(b, d)
		if n == 0 {
			return b
		}
	}
}

func appendString(b []byte, s string) []byte {
	b = binary.BigEndian.AppendUint16(b, uint16(len(s)))
	return append(b, s...)
}

// frame puts the fixed header in front of a packet's variable header and
// payload.
func frame(kind, flags byte, rest []byte) ([]byte, error) {
	if len(rest) > maxRemainingLen {
		return nil, fmt.Errorf("mqtt: packet of %d bytes is over MQTT's limit", len(rest))
	}
	out := make([]byte, 0, len(rest)+5)
	out = append(out, kind<<4|flags)
	out = appendLength(out, len(rest))
	return append(out, rest...), nil
}

type connectFields struct {
	clientID  string
	username  string
	password  string
	keepAlive uint16
}

func encodeConnect(c connectFields) ([]byte, error) {
	var flags byte = 0x02 // clean session
	if c.username != "" {
		flags |= 0x80
		if c.password != "" {
			flags |= 0x40
		}
	}
	b := appendString(nil, "MQTT")
	b = append(b, 4, flags) // protocol level 4 is 3.1.1
	b = binary.BigEndian.AppendUint16(b, c.keepAlive)
	b = appendString(b, c.clientID)
	if c.username != "" {
		b = appendString(b, c.username)
		if c.password != "" {
			b = appendString(b, c.password)
		}
	}
	return frame(typeConnect, 0, b)
}

// connackError is the broker refusing the connection.
type connackError byte

func (e connackError) Error() string {
	switch e {
	case 1:
		return "mqtt: broker refused the connection: unacceptable protocol version"
	case 2:
		return "mqtt: broker refused the connection: client identifier rejected"
	case 3:
		return "mqtt: broker refused the connection: server unavailable"
	case 4:
		return "mqtt: broker refused the connection: bad user name or password"
	case 5:
		return "mqtt: broker refused the connection: not authorized"
	}
	return fmt.Sprintf("mqtt: broker refused the connection: code %d", byte(e))
}

func decodeConnack(p packet) error {
	if p.kind != typeConnack || len(p.body) != 2 {
		return errors.New("mqtt: the broker's first packet is not a CONNACK")
	}
	if p.body[1] != 0 {
		return connackError(p.body[1])
	}
	return nil
}

func encodePublish(topic string, qos byte, id uint16, payload []byte) ([]byte, error) {
	b := make([]byte, 0, 2+len(topic)+2+len(payload))
	b = appendString(b, topic)
	if qos > 0 {
		b = binary.BigEndian.AppendUint16(b, id)
	}
	b = append(b, payload...)
	return frame(typePublish, qos<<1, b)
}

type message struct {
	topic   string
	qos     byte
	id      uint16
	payload []byte
}

func decodePublish(p packet) (message, error) {
	qos := (p.flags >> 1) & 0x03
	if qos > 2 {
		return message{}, errors.New("mqtt: PUBLISH with QoS 3")
	}
	if len(p.body) < 2 {
		return message{}, errors.New("mqtt: short PUBLISH")
	}
	tl := int(binary.BigEndian.Uint16(p.body))
	rest := p.body[2:]
	if len(rest) < tl {
		return message{}, errors.New("mqtt: short PUBLISH topic")
	}
	m := message{topic: string(rest[:tl]), qos: qos}
	rest = rest[tl:]
	if qos > 0 {
		if len(rest) < 2 {
			return message{}, errors.New("mqtt: PUBLISH with no packet identifier")
		}
		m.id = binary.BigEndian.Uint16(rest)
		rest = rest[2:]
	}
	m.payload = rest
	return m, nil
}

// encodeAck is PUBACK, PUBREC or PUBCOMP (flags 0) or PUBREL (flags 2).
func encodeAck(kind byte, id uint16) []byte {
	var flags byte
	if kind == typePubrel {
		flags = 0x02
	}
	return []byte{kind<<4 | flags, 2, byte(id >> 8), byte(id)}
}

func decodeID(p packet) (uint16, error) {
	if len(p.body) < 2 {
		return 0, fmt.Errorf("mqtt: packet type %d with no packet identifier", p.kind)
	}
	return binary.BigEndian.Uint16(p.body), nil
}

func encodeSubscribe(id uint16, filters []Subscription) ([]byte, error) {
	b := binary.BigEndian.AppendUint16(nil, id)
	for _, f := range filters {
		b = appendString(b, f.Filter)
		b = append(b, f.QoS)
	}
	return frame(typeSubscribe, 0x02, b)
}

var (
	pingreq    = []byte{typePingreq << 4, 0}
	disconnect = []byte{typeDisconnect << 4, 0}
)
