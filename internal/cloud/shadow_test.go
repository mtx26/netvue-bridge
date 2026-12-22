package cloud

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var (
	fakeCredentials = Credentials{AccessKeyID: "AKIDFAKE", SecretAccessKey: "secret/fake+key",
		SessionToken: "session/fake+token="}
	signedAt = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
)

func TestSignRequestVector(t *testing.T) {
	// Computed with the helper the real cloud accepted (2026-12-22), on fake keys.
	for _, test := range []struct {
		method, body, signature string
	}{
		{http.MethodGet, "", "1eeacf549b313e2ed7bee3ba1fd20e153f776db983fe202f2181a6e0d6aa6495"},
		{http.MethodPost, `{"state":{"desired":{"flip":true}}}`,
			"94b404d6a826c353e682862a1c274812c88dba428b52f193a9a779d05cde36b4"},
	} {
		request := httptest.NewRequest(test.method,
			"https://abc-ats.iot.eu-central-1.amazonaws.com/things/SERIAL1/shadow", strings.NewReader(test.body))
		signRequest(request, []byte(test.body), fakeCredentials, "eu-central-1", signedAt)
		want := "AWS4-HMAC-SHA256 Credential=AKIDFAKE/20261222/eu-central-1/iotdata/aws4_request, " +
			"SignedHeaders=host;x-amz-date;x-amz-security-token, Signature=" + test.signature
		if got := request.Header.Get("Authorization"); got != want {
			t.Errorf("%s Authorization = %s\nwant %s", test.method, got, want)
		}
		if request.Header.Get("x-amz-date") != "20261222T120000Z" ||
			request.Header.Get("x-amz-security-token") != fakeCredentials.SessionToken {
			t.Errorf("%s headers = %v", test.method, request.Header)
		}
	}
}

func TestPresignURLVector(t *testing.T) {
	got := presignURL("abc-ats.iot.eu-central-1.amazonaws.com", fakeCredentials, "eu-central-1", signedAt)
	want := "wss://abc-ats.iot.eu-central-1.amazonaws.com/mqtt?X-Amz-Algorithm=AWS4-HMAC-SHA256" +
		"&X-Amz-Credential=AKIDFAKE%2F20261222%2Feu-central-1%2Fiotdata%2Faws4_request&X-Amz-Date=20261222T120000Z" +
		"&X-Amz-SignedHeaders=host&X-Amz-Signature=7f2205cb4ecedb1de2a21c094d135e1646afc6b91732c9c0b96b1e757f912a7f" +
		"&X-Amz-Security-Token=session%2Ffake%2Btoken%3D"
	if got != want {
		t.Fatalf("presignURL =\n%s\nwant\n%s", got, want)
	}
}

// fakeIoT is a TLS shadow server; the REST part (login, STS) is a fakeREST.
type fakeIoT struct {
	rest   *fakeREST
	server *httptest.Server
	status int
	writes []string
	types  []string
}

func newFakeIoT(t *testing.T) *fakeIoT {
	f := &fakeIoT{rest: newFakeREST(t)}
	f.rest.handle("GET /v1/sts/client", func(w http.ResponseWriter, r *http.Request) {
		f.types = append(f.types, r.URL.Query().Get("type"))
		fmt.Fprint(w, `{"accessKeyId":"AK","secretAccessKey":"SK","sessionToken":"ST","expireTime":3600}`)
	})
	f.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/things/SERIAL1/shadow" || !strings.HasPrefix(r.Header.Get("Authorization"),
			"AWS4-HMAC-SHA256 Credential=AK/") || r.Header.Get("x-nvs-signature") != "" {
			t.Errorf("shadow request %s %s %v", r.Method, r.URL.Path, r.Header)
		}
		if f.status != 0 {
			w.WriteHeader(f.status)
			fmt.Fprint(w, `{"message":"Forbidden"}`)
			return
		}
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			f.writes = append(f.writes, string(body))
		}
		fmt.Fprint(w, `{"state":{"reported":{"flip":false,"localKey":"k"},"desired":{"flip":true}}}`)
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeIoT) client() *Client {
	client := NewClient(testAccount(), f.rest.endpoints(), f.server.Client())
	return client
}

func (f *fakeIoT) device() Device {
	return Device{Serial: "SERIAL1", GroupID: "group-1", IoTRegion: "eu-central-1",
		IoTEndpoint: strings.TrimPrefix(f.server.URL, "https://")}
}

func TestShadowReadsByAccess(t *testing.T) {
	fake := newFakeIoT(t)
	client := fake.client()
	// One client for the REST and the IoT fakes: the IoT one is TLS.
	client.http = fake.server.Client()
	shadow, err := client.Shadow(context.Background(), fake.device(), false)
	if err != nil {
		t.Fatal(err)
	}
	if shadow.Reported["flip"] != false || shadow.Desired["flip"] != true {
		t.Errorf("shadow = %+v", shadow)
	}
	if _, err := client.Shadow(context.Background(), fake.device(), true); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(fake.types) != "[2 1]" {
		t.Errorf("STS types = %v, want [2 1]", fake.types)
	}
}

func TestUpdateShadowWritesDesiredWithOwnerCredentials(t *testing.T) {
	fake := newFakeIoT(t)
	client := fake.client()
	client.http = fake.server.Client()
	if err := client.UpdateShadow(context.Background(), fake.device(), map[string]any{"flip": true}); err != nil {
		t.Fatal(err)
	}
	if len(fake.writes) != 1 || fake.writes[0] != `{"state":{"desired":{"flip":true}}}` {
		t.Errorf("writes = %v", fake.writes)
	}
	if fmt.Sprint(fake.types) != "[1]" {
		t.Errorf("STS types = %v, want [1]", fake.types)
	}
}

func TestUpdateShadowForbidden(t *testing.T) {
	fake := newFakeIoT(t)
	fake.status = http.StatusForbidden
	client := fake.client()
	client.http = fake.server.Client()
	err := client.UpdateShadow(context.Background(), fake.device(), map[string]any{"flip": true})
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("error = %v, want ErrForbidden", err)
	}
}
