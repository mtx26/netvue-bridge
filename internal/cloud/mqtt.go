package cloud

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// replyTimeout is how long the app waits for a command's reply (APK).
const replyTimeout = 15 * time.Second

// Command sends one command to the camera over MQTT and closes the
// connection: no permanent connection is kept. reported is the camera's
// shadow state, which holds its local key and protocol version. With
// waitReply, it returns the payload of the reply addressed to this command.
func (c *Client) Command(ctx context.Context, device Device, reported map[string]any, topic string,
	payload map[string]any, waitReply bool) (map[string]any, error) {
	localKey, _ := reported["localKey"].(string)
	if localKey == "" {
		return nil, errors.New("the camera's local key is unknown: read its shadow first")
	}
	// Before 102 the app's topics depend on the account and the command
	// (APK); our cameras report 104 (Real).
	if clientVersion(reported) < 102 {
		return nil, errors.New("unsupported camera protocol: commands need version 102 or later")
	}
	// The topics carry the user name, which the login gives.
	if err := c.ensureLogin(ctx); err != nil {
		return nil, err
	}
	username := strings.ToLower(c.Username())
	var filters []string
	if waitReply {
		filters = []string{"cd/" + username + "/#"}
	}
	session, clientID, err := c.openMQTT(ctx, device, filters...)
	if err != nil {
		return nil, err
	}
	defer session.close()

	message := map[string]any{"token": localKey}
	for key, value := range payload {
		message[key] = value
	}
	// control is the only command the app sends without the user name;
	// reboot sends the cloud's owner name, which the caller gives (APK).
	if _, given := message["username"]; topic != "control" && !given {
		message["username"] = username
	}
	messageID := randomUUID()
	envelope, err := json.Marshal(map[string]any{"clientId": clientID, "messageId": messageID, "replyTo": "",
		"version": "1", "payload": message})
	if err != nil {
		return nil, err
	}
	if err := session.write(publishPacket("dc/"+device.Serial+"/"+topic, envelope)); err != nil {
		return nil, mqttFailure("publish", err)
	}
	var reply map[string]any
	for waitReply && reply == nil {
		body, err := session.expect(0x30)
		if err != nil {
			return nil, mqttFailure("reply to "+topic, err)
		}
		if reply, err = matchingReply(body, messageID, "cd", topic); err != nil {
			return nil, err
		}
	}
	return reply, nil
}

// RelayTicket opens one live session through a Netvue relay.
type RelayTicket struct {
	// Address is the relay's TLS host:port.
	Address string
	Ticket  string
}

// RelayTicket asks the cloud for a ticket to the camera's live session
// through the Netvue relay, as the app does away from the camera's network
// (APK; Real with a shared account, 2026-12-23). Only the request of
// protocol 103 and later is sent.
func (c *Client) RelayTicket(ctx context.Context, device Device) (RelayTicket, error) {
	if err := c.ensureLogin(ctx); err != nil {
		return RelayTicket{}, err
	}
	username := strings.ToLower(c.Username())
	session, clientID, err := c.openMQTT(ctx, device, "cs/"+username+"/#")
	if err != nil {
		return RelayTicket{}, err
	}
	defer session.close()
	messageID := randomUUID()
	envelope, err := json.Marshal(map[string]any{"clientId": clientID, "messageId": messageID, "replyTo": "",
		"version": "2", "payload": map[string]any{"callType": 0, "provider": "NV_RELAY", "serialNumber": device.Serial,
			"uname": AppUCID + "/" + c.account.UDID, "username": username}})
	if err != nil {
		return RelayTicket{}, err
	}
	if err := session.write(publishPacket("sc/"+username+"_"+device.Serial+"/play", envelope)); err != nil {
		return RelayTicket{}, mqttFailure("publish", err)
	}
	for {
		body, err := session.expect(0x30)
		if err != nil {
			return RelayTicket{}, mqttFailure("reply to play", err)
		}
		reply, err := matchingReply(body, messageID, "cs", "play")
		if err != nil {
			return RelayTicket{}, err
		}
		if reply == nil {
			continue
		}
		tickets, _ := reply["param"].([]any)
		for _, item := range tickets {
			ticket, _ := item.(map[string]any)
			address, _ := ticket["address"].(string)
			secret, _ := ticket["ticket"].(string)
			// The TLS port alone: the app falls back to the plain one
			// (APK), never observed, where the ticket and the video
			// would travel in clear.
			port, _ := ticket["sslPort"].(float64)
			if address != "" && secret != "" && port >= 1 && port <= 65535 {
				return RelayTicket{Address: net.JoinHostPort(address, strconv.Itoa(int(port))), Ticket: secret}, nil
			}
		}
		return RelayTicket{}, fmt.Errorf("%w: no relay ticket in the reply to play", ErrUnavailable)
	}
}

func mqttFailure(step string, err error) error {
	if errors.Is(err, ErrForbidden) {
		return err
	}
	return unavailable("MQTT "+step, err)
}

// openMQTT connects to the camera's broker as the account and subscribes to
// filters; the caller closes the session. It returns the client id, which
// the messages carry. No permanent connection is kept.
func (c *Client) openMQTT(ctx context.Context, device Device, filters ...string) (*mqttSession, string, error) {
	// MQTT always uses the owner's STS type, whatever the account (APK, Real).
	credentials, err := c.Credentials(ctx, device.GroupID, true)
	if err != nil {
		return nil, "", err
	}
	dialer := websocket.Dialer{Subprotocols: []string{"mqtt"}, HandshakeTimeout: 10 * time.Second}
	if transport, ok := c.http.Transport.(*http.Transport); ok {
		dialer.TLSClientConfig = transport.TLSClientConfig
	}
	conn, response, err := dialer.DialContext(ctx, presignURL(device.IoTEndpoint, credentials, device.IoTRegion, c.now()), nil)
	if err != nil {
		if response != nil && response.StatusCode == http.StatusForbidden {
			return nil, "", fmt.Errorf("%w: MQTT connection", ErrForbidden)
		}
		return nil, "", unavailable("MQTT connection", err)
	}
	// A canceled context ends a wait for the broker.
	session := &mqttSession{conn: conn, stop: context.AfterFunc(ctx, func() { conn.Close() })}
	fail := func(step string, err error) (*mqttSession, string, error) {
		session.close()
		return nil, "", mqttFailure(step, err)
	}
	deadline := time.Now().Add(replyTimeout)
	if limit, ok := ctx.Deadline(); ok && limit.Before(deadline) {
		deadline = limit
	}
	_ = conn.SetReadDeadline(deadline)
	_ = conn.SetWriteDeadline(deadline)

	clientID := strings.ToLower(c.Username()) + ":" + randomDigits(8)
	if err := session.write(connectPacket(clientID)); err != nil {
		return fail("connect", err)
	}
	if body, err := session.expect(0x20); err != nil {
		return fail("connect", err)
	} else if len(body) < 2 {
		return fail("connect", errors.New("short acknowledgement"))
	} else if body[1] != 0 {
		return fail("connect", fmt.Errorf("%w: connection refused (code %d)", ErrForbidden, body[1]))
	}
	for index, filter := range filters {
		if err := session.write(subscribePacket(uint16(index+1), filter)); err != nil {
			return fail("subscribe", err)
		}
		if body, err := session.expect(0x90); err != nil {
			return fail("subscribe", err)
		} else if len(body) < 3 || body[2] == 0x80 {
			return fail("subscribe", fmt.Errorf("%w: subscription refused", ErrForbidden))
		}
	}
	return session, clientID, nil
}

// matchingReply is the payload of a PUBLISH body answering messageID on
// action, nil if it answers something else. As the app, it takes a replyTo
// that is empty or messageID, on {direction}/{user}/{action}..., and an error
// reply as a failure (APK). The camera answers on cd, the cloud on cs.
func matchingReply(body []byte, messageID, direction, action string) (map[string]any, error) {
	if len(body) < 2 {
		return nil, nil
	}
	length := int(binary.BigEndian.Uint16(body))
	if 2+length > len(body) {
		return nil, nil
	}
	parts := strings.Split(string(body[2:2+length]), "/")
	var envelope struct {
		ReplyTo string         `json:"replyTo"`
		Payload map[string]any `json:"payload"`
	}
	if len(parts) < 3 || parts[0] != direction || json.Unmarshal(body[2+length:], &envelope) != nil ||
		envelope.ReplyTo != "" && envelope.ReplyTo != messageID {
		return nil, nil
	}
	switch parts[2] {
	case "error":
		return nil, fmt.Errorf("%w: the camera answered %s with an error (%v)", ErrForbidden, action,
			envelope.Payload["message"])
	case action:
		if envelope.Payload == nil {
			return map[string]any{}, nil
		}
		return envelope.Payload, nil
	}
	return nil, nil
}

func clientVersion(reported map[string]any) int {
	version, _ := reported["protocolVersion"].(map[string]any)
	switch value := version["client"].(type) {
	case string:
		parsed, _ := strconv.Atoi(value)
		return parsed
	case float64:
		return int(value)
	}
	return 0
}

// mqttSession reads MQTT packets from WebSocket messages, which may split
// or group them.
type mqttSession struct {
	conn   *websocket.Conn
	buffer []byte
	stop   func() bool
}

// close says goodbye and closes the connection.
func (s *mqttSession) close() {
	s.stop()
	_ = s.write([]byte{0xe0, 0x00}) // DISCONNECT
	s.conn.Close()
}

func (s *mqttSession) write(packet []byte) error {
	return s.conn.WriteMessage(websocket.BinaryMessage, packet)
}

// expect returns the body of the next packet of that type, skipping others.
func (s *mqttSession) expect(kind byte) ([]byte, error) {
	for {
		header, body, err := s.next()
		if err != nil {
			return nil, err
		}
		if header&0xf0 == kind {
			return body, nil
		}
	}
}

func (s *mqttSession) next() (byte, []byte, error) {
	for {
		if header, body, rest, ok := parsePacket(s.buffer); ok {
			s.buffer = rest
			return header, body, nil
		}
		_, data, err := s.conn.ReadMessage()
		if err != nil {
			return 0, nil, err
		}
		s.buffer = append(s.buffer, data...)
	}
}

func parsePacket(data []byte) (byte, []byte, []byte, bool) {
	length, multiplier := 0, 1
	for index := 1; index < len(data) && index <= 4; index++ {
		length += int(data[index]&0x7f) * multiplier
		multiplier *= 128
		if data[index] < 0x80 {
			start := index + 1
			if start+length > len(data) {
				return 0, nil, nil, false
			}
			return data[0], data[start : start+length], data[start+length:], true
		}
	}
	return 0, nil, nil, false
}

// connectPacket is MQTT 3.1.1's CONNECT: clean session, keepalive 300 s (the
// app's), no will, no user name or password (the URL is signed).
func connectPacket(clientID string) []byte {
	body := []byte{0x00, 0x04, 'M', 'Q', 'T', 'T', 0x04, 0x02, 0x01, 0x2c}
	return packet(0x10, appendString(body, clientID))
}

// subscribePacket subscribes to one topic filter at QoS 0.
func subscribePacket(id uint16, filter string) []byte {
	body := binary.BigEndian.AppendUint16(nil, id)
	return packet(0x82, append(appendString(body, filter), 0x00))
}

// publishPacket is a QoS 0 PUBLISH: no packet id.
func publishPacket(topic string, payload []byte) []byte {
	return packet(0x30, append(appendString(nil, topic), payload...))
}

func packet(header byte, body []byte) []byte {
	encoded := []byte{header}
	length := len(body)
	for {
		digit := byte(length % 128)
		length /= 128
		if length > 0 {
			digit |= 0x80
		}
		encoded = append(encoded, digit)
		if length == 0 {
			break
		}
	}
	return append(encoded, body...)
}

func appendString(data []byte, text string) []byte {
	return append(binary.BigEndian.AppendUint16(data, uint16(len(text))), text...)
}

// randomDigits is the app's client id suffix: 8 random digits.
func randomDigits(count int) string {
	limit := big.NewInt(1)
	for range count {
		limit.Mul(limit, big.NewInt(10))
	}
	value, _ := rand.Int(rand.Reader, limit)
	return fmt.Sprintf("%0*d", count, value)
}
