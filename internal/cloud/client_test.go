package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeREST answers the login and signed requests on one server, standing for
// both hosts, and checks each signature with the token it handed out.
type fakeREST struct {
	t      *testing.T
	server *httptest.Server
	mux    *http.ServeMux
	mu     sync.Mutex
	token  string
	// login counts the logins; replies queue error replies for /v1/test.
	logins, refreshes int
	replies           []func(w http.ResponseWriter)
	loginStatus       int
	// skew is added to the time the server reports and expects.
	skew time.Duration
	// signedTimes are the x-nvs-time headers of the signed requests.
	signedTimes []int64
	// loginClock queues server times to refuse logins with, as ret 84.
	loginClock []int64
}

func newFakeREST(t *testing.T) *fakeREST {
	f := &fakeREST{t: t, token: "tok-1"}
	f.mux = http.NewServeMux()
	f.mux.HandleFunc("POST /users/login", f.login)
	f.mux.HandleFunc("POST /v1/auth/refreshtoken", f.refresh)
	f.mux.HandleFunc("GET /v1/test", f.test)
	f.server = httptest.NewServer(f.mux)
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeREST) endpoints() Endpoints { return Endpoints{API2: f.server.URL, Local: f.server.URL} }

func (f *fakeREST) login(w http.ResponseWriter, r *http.Request) {
	var body map[string]string
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logins++
	if len(f.loginClock) > 0 {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, `{"ret":84,"msg":"{\"time\":%d}"}`, f.loginClock[0])
		f.loginClock = f.loginClock[1:]
		return
	}
	if f.loginStatus != 0 {
		w.WriteHeader(f.loginStatus)
		fmt.Fprint(w, `{"ret":20,"msg":"wrong password"}`)
		return
	}
	if body["username"] != "someone@example.com" || body["password"] != "5f4dcc3b5aa765d61d8327deb882cf99" {
		f.t.Errorf("login body = %v", body)
	}
	if r.Header.Get("x-nvs-signature") != "" {
		f.t.Error("the login is signed")
	}
	if r.Header.Get("x-nvs-ucid") != AppUCID {
		f.t.Error("the login does not send the app's client id")
	}
	json.NewEncoder(w).Encode(map[string]any{
		"userId": 12345, "token": f.token, "refreshToken": "refresh-1", "username": "user_abc",
		"region": "eu-central-1", "localEndpoint": f.server.URL,
	})
}

func (f *fakeREST) checkSignature(r *http.Request) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	want := signature(r.Header.Get("x-nvs-ucid"), r.Header.Get("x-nvs-udid"), r.Header.Get("x-nvs-userid"),
		f.token, r.Header.Get("x-nvs-time"))
	if r.Header.Get("x-nvs-userid") != "12345" || r.Header.Get("x-nvs-ucid") != AppUCID ||
		r.Header.Get("x-nvs-signature") != want {
		return false
	}
	ms, _ := strconv.ParseInt(r.Header.Get("x-nvs-time"), 10, 64)
	f.signedTimes = append(f.signedTimes, ms)
	return true
}

func (f *fakeREST) refresh(w http.ResponseWriter, r *http.Request) {
	var body map[string]string
	_ = json.NewDecoder(r.Body).Decode(&body)
	// Signed with the old token.
	if !f.checkSignature(r) || body["refreshToken"] != "refresh-1" {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"ret":117,"msg":"invalid refresh token"}`)
		return
	}
	f.mu.Lock()
	f.refreshes++
	f.token = "tok-2"
	f.mu.Unlock()
	fmt.Fprint(w, `{"token":"tok-2","refreshToken":"refresh-2"}`)
}

func (f *fakeREST) test(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	var reply func(http.ResponseWriter)
	if len(f.replies) > 0 {
		reply, f.replies = f.replies[0], f.replies[1:]
	}
	f.mu.Unlock()
	if reply != nil {
		reply(w)
		return
	}
	if !f.checkSignature(r) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"ret":73,"msg":"invalid signature"}`)
		return
	}
	fmt.Fprint(w, `{"ok":true}`)
}

// handle serves a signed request; an unsigned one is refused as the cloud does.
func (f *fakeREST) handle(pattern string, handler func(w http.ResponseWriter, r *http.Request)) {
	f.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if !f.checkSignature(r) {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"ret":73,"msg":"invalid signature"}`)
			return
		}
		handler(w, r)
	})
}

func (f *fakeREST) queue(status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replies = append(f.replies, func(w http.ResponseWriter) {
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	})
}

func testAccount() Account {
	account := NewAccount("someone@example.com", "password")
	return account
}

func (c *Client) testGet(ctx context.Context) error {
	var reply struct{ OK bool }
	if err := c.do(ctx, http.MethodGet, c.localURL("/v1/test"), nil, &reply); err != nil {
		return err
	}
	if !reply.OK {
		return errors.New("reply not decoded")
	}
	return nil
}

func TestSignatureChain(t *testing.T) {
	// Computed with the helper the real cloud accepted (2026-12-22), on fake inputs.
	got := signature("0123456789", "0123456789abcdef0123456789abcdef", "12345", "tok-fake", "1766404800000")
	if want := "5284d865e7d92e46bdae78371ece7fc80e79e54216154f6de24e34f439b71473"; got != want {
		t.Fatalf("signature = %s, want %s", got, want)
	}
}

func TestNewAccountDrawsTheDeviceID(t *testing.T) {
	first, second := NewAccount("someone@example.com", "password"), NewAccount("someone@example.com", "password")
	if first.PasswordMD5 != "5f4dcc3b5aa765d61d8327deb882cf99" {
		t.Errorf("PasswordMD5 = %s", first.PasswordMD5)
	}
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(first.UDID) {
		t.Errorf("UDID %q malformed", first.UDID)
	}
	if first.UDID == second.UDID {
		t.Error("the device id is not random")
	}
}

func TestLoginSendsMD5AndKeepsUsername(t *testing.T) {
	fake := newFakeREST(t)
	client := NewClient(testAccount(), Endpoints{API2: fake.server.URL, Local: "http://127.0.0.1:1"}, fake.server.Client())
	if err := client.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	if client.Username() != "user_abc" {
		t.Errorf("Username() = %q", client.Username())
	}
	// The login's localEndpoint replaces the default local host.
	if err := client.testGet(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestRequestLogsInFirst(t *testing.T) {
	fake := newFakeREST(t)
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	if err := client.testGet(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fake.logins != 1 {
		t.Errorf("logins = %d, want 1", fake.logins)
	}
}

func TestClockSkewRetriesOnce(t *testing.T) {
	fake := newFakeREST(t)
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	if err := client.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	server := time.Now().Add(time.Hour).UnixMilli()
	fake.queue(http.StatusBadRequest, fmt.Sprintf(`{"ret":84,"msg":"{\"time\":%d}"}`, server))
	if err := client.testGet(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.signedTimes) != 1 || fake.signedTimes[0] < server-5000 {
		t.Fatalf("replayed times %v, want about %d", fake.signedTimes, server)
	}

	// A server that keeps refusing the time is not asked again and again.
	fake.queue(http.StatusBadRequest, fmt.Sprintf(`{"ret":84,"msg":"{\"time\":%d}"}`, server))
	fake.queue(http.StatusBadRequest, fmt.Sprintf(`{"ret":84,"msg":"{\"time\":%d}"}`, server))
	fake.queue(http.StatusBadRequest, fmt.Sprintf(`{"ret":84,"msg":"{\"time\":%d}"}`, server))
	if err := client.testGet(context.Background()); err == nil {
		t.Fatal("a repeated clock error succeeded")
	}
	if len(fake.replies) != 1 {
		t.Errorf("%d queued replies left, want 1: one replay only", len(fake.replies))
	}
}

func TestExpiredTokenRefreshesThenReplays(t *testing.T) {
	for _, ret := range []int{73, 113} {
		t.Run(strconv.Itoa(ret), func(t *testing.T) {
			fake := newFakeREST(t)
			client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
			if err := client.Login(context.Background()); err != nil {
				t.Fatal(err)
			}
			fake.queue(http.StatusUnauthorized, fmt.Sprintf(`{"ret":%d,"msg":"expired"}`, ret))
			if err := client.testGet(context.Background()); err != nil {
				t.Fatal(err)
			}
			if fake.refreshes != 1 || fake.logins != 1 {
				t.Errorf("refreshes %d, logins %d; want 1 and 1", fake.refreshes, fake.logins)
			}
		})
	}
}

func TestInvalidRefreshLogsInAgain(t *testing.T) {
	for _, ret := range []int{117, 118, 128} {
		t.Run(strconv.Itoa(ret), func(t *testing.T) {
			fake := newFakeREST(t)
			client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
			if err := client.Login(context.Background()); err != nil {
				t.Fatal(err)
			}
			fake.queue(http.StatusUnauthorized, fmt.Sprintf(`{"ret":%d,"msg":"invalid"}`, ret))
			if err := client.testGet(context.Background()); err != nil {
				t.Fatal(err)
			}
			if fake.logins != 2 {
				t.Errorf("logins = %d, want 2", fake.logins)
			}
		})
	}
}

func TestLoginRefusedIsErrLoginRefused(t *testing.T) {
	fake := newFakeREST(t)
	fake.loginStatus = http.StatusUnauthorized
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	if err := client.Login(context.Background()); !errors.Is(err, ErrLoginRefused) {
		t.Fatalf("Login error = %v, want ErrLoginRefused", err)
	}
	// A request does not log in again and again either.
	if err := client.testGet(context.Background()); !errors.Is(err, ErrLoginRefused) {
		t.Fatalf("request error = %v, want ErrLoginRefused", err)
	}
	if fake.logins != 2 {
		t.Errorf("logins = %d, want 2", fake.logins)
	}
}

// TestLoginThrottledIsNotRefused: too many requests is no verdict on the password.
func TestLoginThrottledIsNotRefused(t *testing.T) {
	fake := newFakeREST(t)
	fake.loginStatus = http.StatusTooManyRequests
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	if err := client.Login(context.Background()); err == nil || errors.Is(err, ErrLoginRefused) {
		t.Fatalf("Login error = %v, want an error other than ErrLoginRefused", err)
	}
}

func TestServerErrorIsErrUnavailable(t *testing.T) {
	fake := newFakeREST(t)
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	if err := client.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	fake.queue(http.StatusServiceUnavailable, `busy`)
	if err := client.testGet(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("error = %v, want ErrUnavailable", err)
	}
	unreachable := NewClient(testAccount(), Endpoints{API2: "http://127.0.0.1:1", Local: "http://127.0.0.1:1"},
		&http.Client{Timeout: time.Second})
	if err := unreachable.Login(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unreachable login error = %v, want ErrUnavailable", err)
	}
}

func TestCameraRefusalIsErrForbidden(t *testing.T) {
	fake := newFakeREST(t)
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	fake.queue(http.StatusBadRequest, `{"ret":14,"msg":"not on the account"}`)
	if err := client.testGet(context.Background()); !errors.Is(err, ErrForbidden) {
		t.Fatalf("error = %v, want ErrForbidden", err)
	}
}

// TestLoginFixesClock: a wrong clock at login is not a refused password.
func TestLoginFixesClock(t *testing.T) {
	fake := newFakeREST(t)
	server := time.Now().Add(time.Hour).UnixMilli()
	fake.loginClock = []int64{server}
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	if err := client.Login(context.Background()); err != nil {
		t.Fatalf("login after a clock error: %v", err)
	}
	if err := client.testGet(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fake.logins != 2 || len(fake.signedTimes) != 1 || fake.signedTimes[0] < server-5000 {
		t.Errorf("logins %d, signed times %v, want 2 and about %d", fake.logins, fake.signedTimes, server)
	}
	// Once only.
	fake.loginClock = []int64{server, server}
	if err := client.Login(context.Background()); err == nil || errors.Is(err, ErrLoginRefused) {
		t.Errorf("repeated clock error = %v, want a failure that is not a refusal", err)
	}
}

// TestErrorsHideURLs: request URLs hold serials and IDs; the error keeps
// its cause, a canceled context included.
func TestErrorsHideURLs(t *testing.T) {
	fake := newFakeREST(t)
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	device := Device{Serial: "SERIAL-HIDDEN", WebEndpoint: "http://127.0.0.1:1"}
	_, err := client.TimeZone(context.Background(), device)
	if !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "SERIAL-HIDDEN") {
		t.Errorf("error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.TimeZone(ctx, Device{Serial: "SERIAL-HIDDEN", WebEndpoint: fake.server.URL}); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled request error = %v", err)
	}
}
