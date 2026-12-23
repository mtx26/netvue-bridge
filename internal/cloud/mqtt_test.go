package cloud

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestConnectPacketBytes(t *testing.T) {
	// MQTT 3.1.1 CONNECT written by hand: protocol MQTT level 4, clean
	// session, keepalive 300, client id "u:12345678", nothing else.
	want := []byte{0x10, 0x16, 0x00, 0x04, 'M', 'Q', 'T', 'T', 0x04, 0x02, 0x01, 0x2c,
		0x00, 0x0a, 'u', ':', '1', '2', '3', '4', '5', '6', '7', '8'}
	if got := connectPacket("u:12345678"); !bytes.Equal(got, want) {
		t.Fatalf("connectPacket = % x\nwant % x", got, want)
	}
}

func TestRemainingLengthOverOneByte(t *testing.T) {
	// 321 = 0xc1 0x02 in MQTT's variable length (spec example range).
	packet := publishPacket("t", bytes.Repeat([]byte("x"), 318))
	if packet[0] != 0x30 || packet[1] != 0xc1 || packet[2] != 0x02 {
		t.Fatalf("header = % x", packet[:3])
	}
}

// fakeBroker accepts one WebSocket MQTT connection and records what the
// client sends; its packets are parsed and written here, not by the codec.
type fakeBroker struct {
	t         *testing.T
	server    *httptest.Server
	published chan published
	// reply builds the broker's answer to a publish; nil sends none.
	reply      func(published) (string, []byte)
	subscribed chan string
	query      chan string
	// connack answers CONNECT; nil accepts.
	connack []byte
}

type published struct {
	topic   string
	payload map[string]any
}

func newFakeBroker(t *testing.T) *fakeBroker {
	f := &fakeBroker{t: t, published: make(chan published, 4), subscribed: make(chan string, 4),
		query: make(chan string, 1)}
	upgrader := websocket.Upgrader{Subprotocols: []string{"mqtt"}}
	f.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.query <- r.URL.RawQuery
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			for len(data) > 0 {
				kind, body, rest := splitPacket(t, data)
				data = rest
				switch kind >> 4 {
				case 1: // CONNECT
					if f.connack != nil {
						conn.WriteMessage(websocket.BinaryMessage, f.connack)
						continue
					}
					conn.WriteMessage(websocket.BinaryMessage, []byte{0x20, 0x02, 0x00, 0x00})
				case 8: // SUBSCRIBE: packet id, then topic filters
					id := body[:2]
					length := int(binary.BigEndian.Uint16(body[2:4]))
					f.subscribed <- string(body[4 : 4+length])
					conn.WriteMessage(websocket.BinaryMessage, []byte{0x90, 0x03, id[0], id[1], 0x00})
				case 3: // PUBLISH QoS 0: topic, payload
					length := int(binary.BigEndian.Uint16(body[:2]))
					message := published{topic: string(body[2 : 2+length])}
					if err := json.Unmarshal(body[2+length:], &message.payload); err != nil {
						t.Errorf("publish payload: %v", err)
					}
					f.published <- message
					if f.reply != nil {
						topic, payload := f.reply(message)
						packet := append([]byte{0x00, byte(len(topic))}, topic...)
						packet = append(packet, payload...)
						header := append([]byte{0x30}, testLength(len(packet))...)
						conn.WriteMessage(websocket.BinaryMessage, append(header, packet...))
					}
				case 14: // DISCONNECT
					return
				}
			}
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}

// splitPacket reads one packet: its type byte, body and what follows.
func splitPacket(t *testing.T, data []byte) (byte, []byte, []byte) {
	length, multiplier, index := 0, 1, 1
	for ; index < len(data); index++ {
		length += int(data[index]&0x7f) * multiplier
		multiplier *= 128
		if data[index] < 0x80 {
			break
		}
	}
	start := index + 1
	if start+length > len(data) {
		t.Fatalf("packet % x", data)
	}
	return data[0], data[start : start+length], data[start+length:]
}

// testLength is MQTT's remaining length: 7 bits a byte, high bit to continue.
func testLength(length int) []byte {
	var encoded []byte
	for {
		digit := byte(length % 128)
		length /= 128
		if length > 0 {
			digit |= 0x80
		}
		encoded = append(encoded, digit)
		if length == 0 {
			return encoded
		}
	}
}

func (f *fakeBroker) client(t *testing.T) (*Client, Device) {
	rest := newFakeREST(t)
	rest.handle("GET /v1/sts/client", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("type") != "1" {
			t.Errorf("MQTT with STS type %s, want 1", r.URL.Query().Get("type"))
		}
		w.Write([]byte(`{"accessKeyId":"AK","secretAccessKey":"SK","sessionToken":"ST","expireTime":3600}`))
	})
	client := NewClient(testAccount(), rest.endpoints(), f.server.Client())
	device := Device{Serial: "SERIAL1", GroupID: "group-1", IoTRegion: "eu-central-1",
		IoTEndpoint: strings.TrimPrefix(f.server.URL, "https://")}
	return client, device
}

var reported = map[string]any{"localKey": "local-key", "protocolVersion": map[string]any{"client": "104"}}

func TestCommandWaitsForMatchingReply(t *testing.T) {
	broker := newFakeBroker(t)
	broker.reply = func(message published) (string, []byte) {
		return "cd/user_abc/wifilist", []byte(`{"replyTo":"` + message.payload["messageId"].(string) +
			`","payload":{"wifilist":[{"ssid":"net","signalLevel":-60}]}}`)
	}
	client, device := broker.client(t)
	reply, err := client.Command(context.Background(), device, reported, "wifilist", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if list, _ := reply["wifilist"].([]any); len(list) != 1 {
		t.Fatalf("reply = %v", reply)
	}
	if got := <-broker.subscribed; got != "cd/user_abc/#" {
		t.Errorf("subscribed to %q", got)
	}
	message := <-broker.published
	if message.topic != "dc/SERIAL1/wifilist" {
		t.Errorf("topic = %q", message.topic)
	}
	payload, _ := message.payload["payload"].(map[string]any)
	if payload["token"] != "local-key" || payload["username"] != "user_abc" ||
		message.payload["version"] != "1" || message.payload["replyTo"] != "" ||
		!strings.HasPrefix(message.payload["clientId"].(string), "user_abc:") {
		t.Errorf("message = %v", message.payload)
	}
	if query := <-broker.query; !strings.Contains(query, "X-Amz-Security-Token=ST") {
		t.Errorf("WebSocket query = %s", query)
	}
}

func TestCommandIgnoresOtherReplies(t *testing.T) {
	broker := newFakeBroker(t)
	broker.reply = func(published) (string, []byte) {
		return "cd/user_abc/wifilist", []byte(`{"replyTo":"someone-else","payload":{}}`)
	}
	client, device := broker.client(t)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := client.Command(ctx, device, reported, "wifilist", nil, true); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("error = %v, want ErrUnavailable after the wait", err)
	}
}

func TestControlPayloadHasNoUsername(t *testing.T) {
	broker := newFakeBroker(t)
	client, device := broker.client(t)
	if _, err := client.Command(context.Background(), device, reported, "control",
		map[string]any{"sleep": true}, false); err != nil {
		t.Fatal(err)
	}
	message := <-broker.published
	payload, _ := message.payload["payload"].(map[string]any)
	if message.topic != "dc/SERIAL1/control" || payload["sleep"] != true || payload["token"] != "local-key" {
		t.Errorf("message %s %v", message.topic, message.payload)
	}
	if _, has := payload["username"]; has {
		t.Error("control payload carries the username")
	}
	if len(broker.subscribed) != 0 {
		t.Error("subscribed without waiting for a reply")
	}
}

// TestCommandNeedsProtocol102: the app's older topics depend on the account
// and the command (APK); none of our cameras uses them, so the bridge
// refuses instead of publishing where no camera listens.
func TestCommandNeedsProtocol102(t *testing.T) {
	broker := newFakeBroker(t)
	client, device := broker.client(t)
	device.OwnerName = "owner_x"
	for _, state := range []map[string]any{
		{"localKey": "local-key", "protocolVersion": map[string]any{"client": "101"}},
		{"localKey": "local-key"},
	} {
		if _, err := client.Command(context.Background(), device, state, "reboot", nil, false); err == nil {
			t.Errorf("command sent to a camera reporting %v", state["protocolVersion"])
		}
	}
	if len(broker.published) != 0 {
		t.Error("published to an older topic")
	}
}

func TestCommandRefusedConnect(t *testing.T) {
	for _, test := range []struct {
		connack []byte
		want    error
	}{
		// A broker that sends an empty acknowledgement is broken, not refusing.
		{[]byte{0x20, 0x00}, ErrUnavailable},
		{[]byte{0x20, 0x02, 0x00, 0x05}, ErrForbidden},
	} {
		broker := newFakeBroker(t)
		broker.connack = test.connack
		client, device := broker.client(t)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, err := client.Command(ctx, device, reported, "control", map[string]any{"sleep": true}, false)
		cancel()
		if !errors.Is(err, test.want) {
			t.Errorf("CONNACK % x: error %v, want %v", test.connack, err, test.want)
		}
	}
}

// TestCommandErrorHidesPresignedURL: the presigned URL carries the STS
// credentials, usable until they expire.
func TestCommandErrorHidesPresignedURL(t *testing.T) {
	broker := newFakeBroker(t)
	client, device := broker.client(t)
	device.IoTEndpoint = "bad host"
	_, err := client.Command(context.Background(), device, reported, "control", map[string]any{"sleep": true}, false)
	if err == nil || strings.Contains(err.Error(), "X-Amz") || strings.Contains(err.Error(), "Signature") {
		t.Fatalf("error = %v", err)
	}
}

func TestCommandWithoutLocalKey(t *testing.T) {
	broker := newFakeBroker(t)
	client, device := broker.client(t)
	if _, err := client.Command(context.Background(), device, map[string]any{}, "control",
		map[string]any{"sleep": true}, false); err == nil {
		t.Fatal("a command without the camera's local key was sent")
	}
}

// The app takes a reply on its command's action whose replyTo is its message
// or empty, and an error reply as a failure (APK).
func TestMatchingReplyAsTheApp(t *testing.T) {
	body := func(topic, replyTo string, payload map[string]any) []byte {
		data, _ := json.Marshal(map[string]any{"replyTo": replyTo, "payload": payload})
		return append(binary.BigEndian.AppendUint16(nil, uint16(len(topic))), append([]byte(topic), data...)...)
	}
	networks := map[string]any{"wifilist": []any{}}
	for _, test := range []struct {
		name, topic, replyTo, action string
		want                         map[string]any
		fails                        bool
	}{
		{"its message", "cd/u/wifilist", "m1", "wifilist", networks, false},
		{"empty replyTo", "cd/u/sysupgrade/x", "", "sysupgrade", networks, false},
		{"another message", "cd/u/wifilist", "m2", "wifilist", nil, false},
		{"another action", "cd/u/wifilist", "", "sysupgrade", nil, false},
		{"error for it", "cd/u/error", "m1", "sysupgrade", nil, true},
		{"error for another", "cd/u/error", "m2", "sysupgrade", nil, false},
	} {
		reply, err := matchingReply(body(test.topic, test.replyTo, networks), "m1", "cd", test.action)
		if (err != nil) != test.fails || !reflect.DeepEqual(reply, test.want) {
			t.Errorf("%s: reply %v, error %v", test.name, reply, err)
		}
	}
}

// The request and the answer of the real test of 2026-12-23, identifiers
// replaced: the relay's TLS port is the one dialed.
func TestRelayTicketAsksPlayAndTakesTheTLSPort(t *testing.T) {
	broker := newFakeBroker(t)
	broker.reply = func(message published) (string, []byte) {
		return "cs/user_abc/play", []byte(`{"clientId":"server","version":"2","messageId":"x","replyTo":"` +
			message.payload["messageId"].(string) + `","payload":{"callType":0,"serialNumber":"SERIAL1","sensorId":0,` +
			`"param":[{"address":"192.0.2.7","port":6688,"sslPort":6699,"ticket":"secret-ticket","type":3}],` +
			`"provider":"NV_RELAY"}}`)
	}
	client, device := broker.client(t)
	ticket, err := client.RelayTicket(context.Background(), device)
	if err != nil {
		t.Fatal(err)
	}
	if ticket != (RelayTicket{Address: "192.0.2.7:6699", Ticket: "secret-ticket"}) {
		t.Fatalf("ticket = %+v", ticket)
	}
	if got := <-broker.subscribed; got != "cs/user_abc/#" {
		t.Errorf("subscribed to %q", got)
	}
	message := <-broker.published
	if message.topic != "sc/user_abc_SERIAL1/play" {
		t.Errorf("topic = %q", message.topic)
	}
	want := map[string]any{"callType": 0.0, "provider": "NV_RELAY", "serialNumber": "SERIAL1",
		"uname": AppUCID + "/" + client.account.UDID, "username": "user_abc"}
	if payload, _ := message.payload["payload"].(map[string]any); !reflect.DeepEqual(payload, want) ||
		message.payload["version"] != "2" || message.payload["replyTo"] != "" {
		t.Errorf("message = %v", message.payload)
	}
}

func TestRelayTicketFailures(t *testing.T) {
	for name, test := range map[string]struct {
		topic, payload string
		want           error
	}{
		// Without a TLS port the app dials the other one (APK).
		"no ticket":   {"cs/user_abc/play", `{"param":[]}`, ErrUnavailable},
		"no address":  {"cs/user_abc/play", `{"param":[{"port":6688,"ticket":"t"}]}`, ErrUnavailable},
		"error reply": {"cs/user_abc/error", `{"message":"refused"}`, ErrForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			broker := newFakeBroker(t)
			broker.reply = func(message published) (string, []byte) {
				return test.topic, []byte(`{"replyTo":"` + message.payload["messageId"].(string) + `","payload":` + test.payload + `}`)
			}
			client, device := broker.client(t)
			if _, err := client.RelayTicket(context.Background(), device); !errors.Is(err, test.want) {
				t.Fatalf("error = %v, want %v", err, test.want)
			}
		})
	}
}

func TestRelayTicketFallsBackToThePlainPort(t *testing.T) {
	broker := newFakeBroker(t)
	broker.reply = func(message published) (string, []byte) {
		return "cs/user_abc/play", []byte(`{"replyTo":"` + message.payload["messageId"].(string) +
			`","payload":{"param":[{"address":"192.0.2.7","port":6688,"ticket":"t"}]}}`)
	}
	client, device := broker.client(t)
	ticket, err := client.RelayTicket(context.Background(), device)
	if err != nil || ticket.Address != "192.0.2.7:6688" {
		t.Fatalf("ticket = %+v, %v", ticket, err)
	}
}
