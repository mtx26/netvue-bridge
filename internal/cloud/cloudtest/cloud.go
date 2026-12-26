// Package cloudtest is a fake Netvue cloud for tests: REST, the cameras'
// shadows and MQTT commands on one TLS server. It checks every nvs1 and SigV4
// signature with its own code, so it does not only agree with the client.
package cloudtest

import (
	"cmp"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/mtx26/netvue-bridge/internal/cloud"
)

// Published is an MQTT command a client sent to a camera.
type Published struct {
	Topic   string
	Payload map[string]any
}

type user struct {
	passwordMD5, username, userID, token string
	// locale is what the account's sign-up sent.
	locale string
	// resetAsked is its last password reset e-mail.
	resetAsked time.Time
}

// share is one of a camera's shares, with the invitee's user name.
type share struct {
	id      int
	user    string
	enabled bool
}

// ShareView is a share as a test checks it.
type ShareView struct {
	User    string
	Enabled bool
}

type camera struct {
	serial, owner string
	// offlineToken is what discovery announces; set for a camera to bind.
	offlineToken, bindingKey string
	// shared stay visible to the invitee while paused: the real behaviour is
	// unknown and the bridge does not depend on it.
	shared      []*share
	ability     cloud.Ability
	reported    map[string]any
	desired     map[string]any
	alerts      map[string]any
	timeZone    cloud.TimeZone
	name        string
	newest      string // newestFirmware, romVersion when empty
	writes      []map[string]any
	alertWrites []map[string]any
	commands    []Published
	// relay gives the relay's host:port and a ticket for a live session.
	relay func() (address, ticket string)
	// device is the simulated camera behind this entry, if any.
	device Device
}

// Device is a simulated camera behind a cloud entry: the cloud tells it what
// a real camera learns from AWS IoT, in order and outside the cloud's lock.
type Device interface {
	// Reported gets a copy of the camera's whole reported state each time
	// the cloud changes it: an applied shadow write, a control command.
	Reported(state map[string]any)
	// Command gets an MQTT command the cloud accepted: its action (control,
	// reboot, sysupgrade, extformat) and its payload.
	Command(action string, payload map[string]any)
}

// Cloud is the fake; its fields are set before the requests they affect.
type Cloud struct {
	url    string
	client *http.Client
	mu     sync.Mutex
	// events are the calls to the devices, made in order by one goroutine;
	// the queue has no bound, so that queuing under mu never waits for a
	// device that calls the cloud back.
	events     []func()
	eventsMu   sync.Mutex
	eventsMore *sync.Cond
	users      map[string]*user // by e-mail
	// cameras by serial, in the order added.
	cameras map[string]*camera
	order   []string
	// ApplyDelay is how long a camera takes to apply a desired write.
	ApplyDelay time.Duration
	// WiFiNetworks answer wifilist.
	WiFiNetworks []map[string]any
	down         bool
	delay        time.Duration
	refuseLogins bool
	failNext     []int
	logins       int
	attempts     map[string]int // login attempts by e-mail
	reads        map[string]int // shadow reads by serial
	lastShare    int
}

func New(t testing.TB) *Cloud {
	f, handler := NewHandler("")
	server := httptest.NewTLSServer(handler)
	f.url, f.client = server.URL, server.Client()
	t.Cleanup(server.Close)
	return f
}

// NewHandler makes a fake to serve outside a test, over TLS; url is the
// https address its clients reach it at, which it announces as the cameras'
// endpoints.
func NewHandler(url string) (*Cloud, http.Handler) {
	f := &Cloud{url: url, users: map[string]*user{}, cameras: map[string]*camera{},
		WiFiNetworks: []map[string]any{{"ssid": "home", "cryptType": 4, "hidden": false, "signalLevel": -48}}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /users/login", f.login)
	mux.HandleFunc("POST /v1/users/v4", f.signUp)
	mux.HandleFunc("POST /v1/user/passreset", f.resetPassword)
	mux.HandleFunc("GET /v1/sharings/device/{id}", f.signed(f.shares))
	mux.HandleFunc("POST /v1/sharings", f.signed(f.share))
	mux.HandleFunc("PUT /v1/sharing/{id}", f.signed(f.setShare))
	mux.HandleFunc("DELETE /v1/sharing/{id}", f.signed(f.setShare))
	mux.HandleFunc("DELETE /v1/device/{id}", f.signed(f.leave))
	mux.HandleFunc("GET /v1/devices/v3", f.signed(f.devices))
	mux.HandleFunc("POST /v1/device/0/v2", f.signed(f.bind))
	mux.HandleFunc("GET /v1/sts/client", f.signed(f.sts))
	mux.HandleFunc("GET /devices/{serial}/settings", f.signed(f.getAlerts))
	mux.HandleFunc("PUT /devices/{serial}/settings", f.signed(f.putAlerts))
	mux.HandleFunc("GET /v1/device/{serial}/timezone", f.signed(f.getTimeZone))
	mux.HandleFunc("POST /v1/device/{serial}/timezone", f.signed(f.setTimeZone))
	mux.HandleFunc("PUT /v1/device/{id}", f.signed(f.rename))
	mux.HandleFunc("GET /things/{serial}/shadow", f.shadow)
	mux.HandleFunc("POST /things/{serial}/shadow", f.shadow)
	mux.HandleFunc("GET /mqtt", f.mqtt)
	return f, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		down, delay := f.down, f.delay
		var status int
		if len(f.failNext) > 0 {
			status, f.failNext = f.failNext[0], f.failNext[1:]
		}
		f.mu.Unlock()
		time.Sleep(delay)
		switch {
		case down:
			http.Error(w, "down", http.StatusServiceUnavailable)
		case status != 0:
			w.WriteHeader(status)
			fmt.Fprint(w, `{"ret":0,"msg":"injected failure"}`)
		default:
			mux.ServeHTTP(w, r)
		}
	})
}

// Attach puts a simulated camera behind an entry.
func (f *Cloud) Attach(serial string, device Device) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.eventsMore == nil {
		f.eventsMore = sync.NewCond(&f.eventsMu)
		// Lives as long as the fake: a test's or a bench process's.
		go func() {
			for {
				f.eventsMu.Lock()
				for len(f.events) == 0 {
					f.eventsMore.Wait()
				}
				calls := f.events
				f.events = nil
				f.eventsMu.Unlock()
				for _, call := range calls {
					call()
				}
			}
		}()
	}
	f.cameras[serial].device = device
}

// queue adds a call to a device.
func (f *Cloud) queue(call func()) {
	f.eventsMu.Lock()
	f.events = append(f.events, call)
	f.eventsMu.Unlock()
	f.eventsMore.Signal()
}

// Tell sends the camera's device its reported state, in order with the
// cloud's own changes: for a value the camera reported aside, with
// SetReported, that it must follow too.
func (f *Cloud) Tell(serial string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.changed(f.cameras[serial])
}

// changed tells the camera's device its reported state; called with mu held.
func (f *Cloud) changed(c *camera) {
	if device := c.device; device != nil {
		state := clone(c.reported)
		f.queue(func() { device.Reported(state) })
	}
}

// NewestFirmware is the version the cloud offers the camera.
func (f *Cloud) NewestFirmware(serial string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cameras[serial].newestFirmware()
}

// newestFirmware is the offered version, the installed one when none is set.
func (c *camera) newestFirmware() string {
	installed, _ := c.reported["romVersion"].(string)
	return cmp.Or(c.newest, installed)
}

// SetDelay makes every request wait before its answer, as a slow cloud.
func (f *Cloud) SetDelay(delay time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.delay = delay
}

func (f *Cloud) Endpoints() cloud.Endpoints {
	return cloud.Endpoints{API2: f.url, Local: f.url}
}

// HTTPClient trusts the fake's certificate.
func (f *Cloud) HTTPClient() *http.Client { return f.client }

func (f *Cloud) host() string { return strings.TrimPrefix(f.url, "https://") }

// AddUser adds an account; username is the login reply's, not the e-mail.
func (f *Cloud) AddUser(email, password, username string) {
	sum := md5.Sum([]byte(password))
	f.mu.Lock()
	defer f.mu.Unlock()
	f.addUser(email, hex.EncodeToString(sum[:]), username)
}

func (f *Cloud) addUser(email, passwordMD5, username string) *user {
	account := &user{passwordMD5: passwordMD5, username: username, userID: strconv.Itoa(1000 + len(f.users))}
	if account.username == "" {
		account.username = "user_" + account.userID
	}
	f.users[email] = account
	return account
}

// AddCamera adds a camera owned by the user name owner, shared with others.
func (f *Cloud) AddCamera(serial string, ability cloud.Ability, owner string, sharedWith ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var shared []*share
	for _, name := range sharedWith {
		f.lastShare++
		shared = append(shared, &share{id: 7000 + f.lastShare, user: name, enabled: true})
	}
	f.cameras[serial] = &camera{serial: serial, owner: owner, shared: shared, ability: ability,
		reported: map[string]any{
			"localKey": "local-key-" + serial, "protocolVersion": map[string]any{"client": "104"},
			"connected": true, "sleep": false, "romVersion": "4203411735",
			"netStatus": map[string]any{"wifiSsid": "home", "wifiSignalStrength": -55},
		},
		desired: map[string]any{},
		alerts: map[string]any{"motion": map[string]any{"cooldownInS": 300},
			"push": map[string]any{"motion": map[string]any{"enable": true, "useFilter": false, "filters": []any{}}}},
		timeZone: cloud.TimeZone{Name: "Europe/Paris", Offset: 200, SummerTime: true},
		name:     "Camera " + serial,
	}
	f.order = append(f.order, serial)
}

// SetRelay makes the cloud answer the camera's play requests with what relay
// gives: the relay's TLS host:port and a ticket.
func (f *Cloud) SetRelay(serial string, relay func() (address, ticket string)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cameras[serial].relay = relay
}

// AddUnbound adds a reset camera, on no account until a client binds it with
// a token derived from offlineToken.
func (f *Cloud) AddUnbound(serial, offlineToken string, ability cloud.Ability) {
	f.AddCamera(serial, ability, "")
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.cameras[serial]
	c.offlineToken, c.timeZone = offlineToken, cloud.TimeZone{}
}

// Binding is the owner a camera was bound to, the registration key sent and
// the time zone the camera holds.
func (f *Cloud) Binding(serial string) (owner, key string, zone cloud.TimeZone) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.cameras[serial]
	return c.owner, c.bindingKey, c.timeZone
}

// SetReported sets a reported value at a dotted path, as the camera would.
func (f *Cloud) SetReported(serial, path string, value any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	setPath(f.cameras[serial].reported, path, value)
}

// SetName names the camera, as its owner does in the app.
func (f *Cloud) SetName(serial, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cameras[serial].name = name
}

// SetNewestFirmware sets the version the cloud offers the camera.
func (f *Cloud) SetNewestFirmware(serial, version string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cameras[serial].newest = version
}

// Reported is a copy of the camera's reported state.
func (f *Cloud) Reported(serial string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return clone(f.cameras[serial].reported)
}

// Writes are the shadow desired documents written, in order.
func (f *Cloud) Writes(serial string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.cameras[serial].writes...)
}

// AlertWrites are the REST alert settings bodies written, in order.
func (f *Cloud) AlertWrites(serial string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.cameras[serial].alertWrites...)
}

// Shares are the camera's shares, in the order made.
func (f *Cloud) Shares(serial string) []ShareView {
	f.mu.Lock()
	defer f.mu.Unlock()
	var views []ShareView
	for _, item := range f.cameras[serial].shared {
		views = append(views, ShareView{User: item.user, Enabled: item.enabled})
	}
	return views
}

// PauseShare pauses the camera's share with user, as its owner would.
func (f *Cloud) PauseShare(serial, user string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, item := range f.cameras[serial].shared {
		if item.user == user {
			item.enabled = false
		}
	}
}

// Commands are the MQTT commands published to the camera, in order.
func (f *Cloud) Commands(serial string) []Published {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Published(nil), f.cameras[serial].commands...)
}

// SetDown makes every request fail with HTTP 503.
func (f *Cloud) SetDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = down
}

// RefuseLogins refuses every password.
func (f *Cloud) RefuseLogins(refuse bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refuseLogins = refuse
}

// ExpireTokens invalidates every token: the next signed request is refused
// with ret 73, and the client renews its token or logs in again.
func (f *Cloud) ExpireTokens() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, account := range f.users {
		account.token = ""
	}
}

// SignUpLocale is the locale the account of that e-mail signed up with.
func (f *Cloud) SignUpLocale(email string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if account := f.users[email]; account != nil {
		return account.locale
	}
	return ""
}

// FailNext answers the next request with status, whatever it is.
func (f *Cloud) FailNext(status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failNext = append(f.failNext, status)
}

// Logins counts the successful logins.
func (f *Cloud) Logins() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.logins
}

// ShadowReads counts the reads of a camera's shadow.
func (f *Cloud) ShadowReads(serial string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads[serial]
}

// LoginAttempts counts the logins tried with email, refused ones included.
func (f *Cloud) LoginAttempts(email string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attempts[email]
}

func (f *Cloud) login(w http.ResponseWriter, r *http.Request) {
	var body struct{ Username, Password string }
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.attempts == nil {
		f.attempts = map[string]int{}
	}
	f.attempts[body.Username]++
	account := f.users[body.Username]
	if f.refuseLogins || account == nil || account.passwordMD5 != body.Password {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"ret":20,"msg":"wrong user name or password"}`)
		return
	}
	f.logins++
	account.token = fmt.Sprintf("token-%s-%d", account.userID, f.logins)
	json.NewEncoder(w).Encode(map[string]any{"userId": json.Number(account.userID), "token": account.token,
		"refreshToken": "refresh-" + account.token, "username": account.username, "region": "eu-central-1",
		"localEndpoint": f.url})
}

// signUp answers ret 4 for a known e-mail, as the cloud does (APK). The new
// user's name is not its e-mail, as the real ones.
func (f *Cloud) signUp(w http.ResponseWriter, r *http.Request) {
	var body struct{ Email, Locale, Password, Phone string }
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Email == "" || len(body.Password) != 32 {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	// A random client id got ret 35 before the e-mail was checked; the same
	// sign-up with the app's id was accepted (Real, 2026-12-23).
	if r.Header.Get("x-nvs-ucid") != cloud.AppUCID {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"ret":35,"msg":"client not exists"}`)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.findUser(body.Email) != nil {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"ret":4,"msg":"email has been taken"}`)
		return
	}
	account := f.addUser(body.Email, body.Password, "")
	account.locale = body.Locale
	json.NewEncoder(w).Encode(map[string]any{"userID": json.Number(account.userID)})
}

// resetPassword answers as the cloud does (Real, 2026-12-24): 204 with the
// e-mail sent, ret 27 for another one within a minute, ret 2 for an unknown
// e-mail. The e-mail's link and Netvue's page are not played.
func (f *Cloud) resetPassword(w http.ResponseWriter, r *http.Request) {
	var body struct{ Username string }
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	account := f.findUser(body.Username)
	switch {
	case account == nil:
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"ret":2,"msg":"user not exists"}`)
	case time.Since(account.resetAsked) < time.Minute:
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"ret":27,"msg":"reset too often"}`)
	default:
		account.resetAsked = time.Now()
		w.WriteHeader(http.StatusNoContent)
	}
}

// findUser finds an account by user name or e-mail, case ignored.
func (f *Cloud) findUser(name string) *user {
	for email, account := range f.users {
		if strings.EqualFold(email, name) || strings.EqualFold(account.username, name) {
			return account
		}
	}
	return nil
}

// signed checks nvs1 and passes the caller's account to the handler.
func (f *Cloud) signed(handler func(http.ResponseWriter, *http.Request, *user)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		var caller *user
		for _, account := range f.users {
			if account.userID == r.Header.Get("x-nvs-userid") && account.token != "" {
				caller = account
			}
		}
		valid := caller != nil && r.Header.Get("x-nvs-signature") == nvs1(r.Header.Get("x-nvs-ucid"),
			r.Header.Get("x-nvs-udid"), caller.userID, caller.token, r.Header.Get("x-nvs-time"))
		f.mu.Unlock()
		if !valid {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"ret":73,"msg":"invalid signature"}`)
			return
		}
		handler(w, r, caller)
	}
}

func nvs1(ucid, udid, userID, token, now string) string {
	key := hmacHex(ucid, "nvs1"+token)
	for _, message := range []string{udid, userID, now} {
		key = hmacHex(message, key)
	}
	return hmacHex("nvs1_request", key)
}

func hmacHex(message, key string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(message))
	return hex.EncodeToString(mac.Sum(nil))
}

// visible is whether the account owns the camera or has it shared.
func (c *camera) visible(account *user) bool {
	if strings.EqualFold(c.owner, account.username) {
		return true
	}
	return c.shareOf(account) >= 0
}

// shareOf is the index of the account's share of the camera, -1 if none.
func (c *camera) shareOf(account *user) int {
	return slices.IndexFunc(c.shared, func(item *share) bool { return strings.EqualFold(item.user, account.username) })
}

// cameraByID finds a camera by the deviceID of the list.
func (f *Cloud) cameraByID(id string) *camera {
	for index, serial := range f.order {
		if strconv.Itoa(500000+index) == id {
			return f.cameras[serial]
		}
	}
	return nil
}

func refuse(w http.ResponseWriter, ret int) {
	w.WriteHeader(http.StatusBadRequest)
	fmt.Fprintf(w, `{"ret":%d,"msg":"refused"}`, ret)
}

// shares answers the owner only, ret 14 otherwise.
func (f *Cloud) shares(w http.ResponseWriter, r *http.Request, account *user) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.cameraByID(r.PathValue("id"))
	if c == nil || !strings.EqualFold(c.owner, account.username) {
		refuse(w, 14)
		return
	}
	var sharings []map[string]any
	for _, item := range c.shared {
		sharings = append(sharings, map[string]any{"SID": item.id, "TE": item.user, "EE": item.enabled, "IC": ""})
	}
	// The app reads an absent list as empty.
	reply := map[string]any{}
	if sharings != nil {
		reply["sharings"] = sharings
	}
	json.NewEncoder(w).Encode(reply)
}

// share refuses with the app's wire codes: 14 not the owner, 2 no such user,
// 30 the owner, 29 already shared.
func (f *Cloud) share(w http.ResponseWriter, r *http.Request, account *user) {
	var body struct {
		DeviceID int    `json:"deviceid"`
		Username string `json:"username"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.cameraByID(strconv.Itoa(body.DeviceID))
	invitee := f.findUser(body.Username)
	switch {
	case c == nil || !strings.EqualFold(c.owner, account.username):
		refuse(w, 14)
	case invitee == nil:
		refuse(w, 2)
	case strings.EqualFold(c.owner, invitee.username):
		refuse(w, 30)
	case c.shareOf(invitee) >= 0:
		refuse(w, 29)
	default:
		f.lastShare++
		c.shared = append(c.shared, &share{id: 7000 + f.lastShare, user: invitee.username, enabled: true})
		json.NewEncoder(w).Encode(map[string]any{"sharingid": 7000 + f.lastShare})
	}
}

// setShare pauses or resumes (PUT) or removes (DELETE) a share of the
// caller's camera. An unknown share answers 43, the app's "sharing not
// exists" (a hint: the real code is unknown).
func (f *Cloud) setShare(w http.ResponseWriter, r *http.Request, account *user) {
	var body struct {
		Enable *bool `json:"enable"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || (r.Method == http.MethodPut) != (body.Enable != nil) {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.cameras {
		for index, item := range c.shared {
			if strconv.Itoa(item.id) != r.PathValue("id") {
				continue
			}
			switch {
			case !strings.EqualFold(c.owner, account.username):
				refuse(w, 14)
			case body.Enable != nil:
				item.enabled = *body.Enable
			default:
				c.shared = slices.Delete(c.shared, index, index+1)
			}
			return
		}
	}
	refuse(w, 43)
}

// leave removes the caller's share of a camera, ret 15 when there is none.
// Unbinding an owned camera is not faked: the bridge does not offer it.
func (f *Cloud) leave(w http.ResponseWriter, r *http.Request, account *user) {
	if r.URL.Query().Get("type") != "shared" {
		http.Error(w, "only type=shared is faked", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.cameraByID(r.PathValue("id"))
	if c == nil {
		refuse(w, 13)
		return
	}
	index := c.shareOf(account)
	if index < 0 {
		refuse(w, 15)
		return
	}
	c.shared = slices.Delete(c.shared, index, index+1)
}

func (f *Cloud) devices(w http.ResponseWriter, _ *http.Request, account *user) {
	f.mu.Lock()
	defer f.mu.Unlock()
	devices := []map[string]any{}
	for index, serial := range f.order {
		c := f.cameras[serial]
		if !c.visible(account) {
			continue
		}
		devices = append(devices, map[string]any{
			"serialNumber": serial, "deviceID": 500000 + index, "deviceName": c.name, "groupId": "group-" + serial,
			"iotRegion": "eu-central-1", "iotEndpoint": f.host(), "ownerName": c.owner, "webEndpoint": f.url,
			"currentFirmware": c.reported["romVersion"], "newestFirmware": c.newestFirmware(),
			"ability": fmt.Sprintf(`{"CN":%d,"CN2":%d,"VI":%d}`, c.ability.CN, c.ability.CN2, c.ability.VI),
		})
	}
	json.NewEncoder(w).Encode(map[string]any{"devices": devices})
}

// Access keys name the account and the STS type: the fake knows who signs.
func (f *Cloud) sts(w http.ResponseWriter, r *http.Request, account *user) {
	key := "AK-" + account.userID + "-" + r.URL.Query().Get("type")
	json.NewEncoder(w).Encode(map[string]any{"accessKeyId": key, "secretAccessKey": "SK-" + key,
		"sessionToken": "ST-" + key, "expireTime": 3600})
}

// caller finds the account and STS type of an access key.
func (f *Cloud) caller(key string) (*user, string) {
	parts := strings.Split(key, "-")
	if len(parts) != 3 || parts[0] != "AK" {
		return nil, ""
	}
	for _, account := range f.users {
		if account.userID == parts[1] {
			return account, parts[2]
		}
	}
	return nil, ""
}

func (f *Cloud) cameraFor(w http.ResponseWriter, serial string, account *user) *camera {
	c := f.cameras[serial]
	if c == nil || !c.visible(account) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"ret":14,"msg":"not on the account"}`)
		return nil
	}
	return c
}

// bind answers as the cloud does: 28 when the camera is already the caller's,
// 12 when it is someone else's. For a serial it does not know, the cloud's
// reply is unknown: the fake answers ret 13, the app's ERR_DEVICE_NOT_EXISTS.
func (f *Cloud) bind(w http.ResponseWriter, r *http.Request, account *user) {
	var body struct{ SerialNumber, Name, Token, Key string }
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.cameras[body.SerialNumber]
	switch {
	case c == nil:
		refuse(w, 13)
	case strings.EqualFold(c.owner, account.username):
		refuse(w, 28)
	case c.owner != "":
		refuse(w, 12)
	case !validBindingToken(body.Token, c.offlineToken):
		refuse(w, 400)
	default:
		c.owner, c.name, c.bindingKey = account.username, body.Name, body.Key
	}
}

// validBindingToken accepts the app's token1 of this hour or the last one.
func validBindingToken(token, offlineToken string) bool {
	hours := time.Now().UnixMilli() / 3600000
	for _, h := range []int64{hours, hours - 1} {
		prefix := fmt.Sprintf("%06x", h)
		if len(offlineToken) == 8 && token == prefix+offlineToken[:4]+hmacHex(offlineToken, prefix)[:4] {
			return true
		}
	}
	return false
}

func (f *Cloud) getAlerts(w http.ResponseWriter, r *http.Request, account *user) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.cameraFor(w, r.PathValue("serial"), account); c != nil {
		json.NewEncoder(w).Encode(c.alerts)
	}
}

func (f *Cloud) putAlerts(w http.ResponseWriter, r *http.Request, account *user) {
	var patch map[string]any
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.cameraFor(w, r.PathValue("serial"), account); c != nil {
		c.alertWrites = append(c.alertWrites, patch)
		merge(c.alerts, patch)
	}
}

func (f *Cloud) getTimeZone(w http.ResponseWriter, r *http.Request, account *user) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.cameraFor(w, r.PathValue("serial"), account); c != nil {
		json.NewEncoder(w).Encode(c.timeZone)
	}
}

func (f *Cloud) setTimeZone(w http.ResponseWriter, r *http.Request, account *user) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.cameraFor(w, r.PathValue("serial"), account); c != nil {
		_ = json.NewDecoder(r.Body).Decode(&c.timeZone)
	}
}

func (f *Cloud) rename(w http.ResponseWriter, r *http.Request, account *user) {
	var body struct{ Name string }
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.cameraByID(r.PathValue("id")); c != nil && strings.EqualFold(c.owner, account.username) {
		c.name = body.Name
		return
	}
	refuse(w, 14)
}

// shadow checks SigV4 and the real access rules: STS type 1 reads only for
// the owner, and only the owner writes.
func (f *Cloud) shadow(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	account, kind := f.checkSigV4(r, body)
	c := f.cameras[r.PathValue("serial")]
	if account == nil || c == nil || !c.visible(account) {
		http.Error(w, `{"message":"Forbidden"}`, http.StatusForbidden)
		return
	}
	owner := strings.EqualFold(c.owner, account.username)
	if (kind == "1" && !owner) || (r.Method == http.MethodPost && !owner) {
		http.Error(w, `{"message":"Forbidden"}`, http.StatusForbidden)
		return
	}
	if r.Method == http.MethodGet {
		if f.reads == nil {
			f.reads = map[string]int{}
		}
		f.reads[r.PathValue("serial")]++
	}
	if r.Method == http.MethodPost {
		var update struct {
			State struct {
				Desired map[string]any `json:"desired"`
			} `json:"state"`
		}
		if err := json.Unmarshal(body, &update); err != nil || update.State.Desired == nil {
			http.Error(w, `{"message":"bad shadow document"}`, http.StatusBadRequest)
			return
		}
		c.writes = append(c.writes, update.State.Desired)
		merge(c.desired, update.State.Desired)
		desired := clone(update.State.Desired)
		if f.ApplyDelay > 0 {
			time.AfterFunc(f.ApplyDelay, func() {
				f.mu.Lock()
				defer f.mu.Unlock()
				merge(c.reported, desired)
				f.changed(c)
			})
		} else {
			merge(c.reported, desired)
			f.changed(c)
		}
	}
	state := map[string]any{"reported": c.reported}
	if len(c.desired) > 0 {
		state["desired"] = c.desired
	}
	json.NewEncoder(w).Encode(map[string]any{"state": state})
}

// checkSigV4 recomputes the header signature; the caller holds f.mu.
func (f *Cloud) checkSigV4(r *http.Request, body []byte) (*user, string) {
	authorization := r.Header.Get("Authorization")
	const prefix = "AWS4-HMAC-SHA256 Credential="
	if !strings.HasPrefix(authorization, prefix) {
		return nil, ""
	}
	fields := strings.Split(strings.TrimPrefix(authorization, prefix), ", ")
	if len(fields) != 3 {
		return nil, ""
	}
	credential := strings.SplitN(fields[0], "/", 2)
	account, kind := f.caller(credential[0])
	if account == nil || len(credential) != 2 {
		return nil, ""
	}
	stamp, token := r.Header.Get("x-amz-date"), r.Header.Get("x-amz-security-token")
	payload := sha256.Sum256(body)
	canonical := strings.Join([]string{r.Method, r.URL.EscapedPath(), r.URL.RawQuery,
		"host:" + r.Host + "\nx-amz-date:" + stamp + "\nx-amz-security-token:" + token + "\n",
		"host;x-amz-date;x-amz-security-token", hex.EncodeToString(payload[:])}, "\n")
	if token != "ST-"+credential[0] || fields[2] != "Signature="+sigV4(canonical, credential[0], stamp) {
		return nil, ""
	}
	return account, kind
}

func sigV4(canonical, accessKey, stamp string) string {
	if len(stamp) < 8 {
		return ""
	}
	hash := sha256.Sum256([]byte(canonical))
	scope := stamp[:8] + "/eu-central-1/iotdata/aws4_request"
	key := []byte("AWS4SK-" + accessKey)
	for _, part := range []string{stamp[:8], "eu-central-1", "iotdata", "aws4_request",
		"AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + hex.EncodeToString(hash[:])} {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(part))
		key = mac.Sum(nil)
	}
	return hex.EncodeToString(key)
}

// mqtt serves one MQTT 3.1.1 session over WebSocket, presigned as AWS IoT wants.
func (f *Cloud) mqtt(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	credential := strings.SplitN(query.Get("X-Amz-Credential"), "/", 2)
	stamp := query.Get("X-Amz-Date")
	// The canonical query is the signed part, before the signature.
	signed := r.URL.RawQuery[:max(0, strings.Index(r.URL.RawQuery, "&X-Amz-Signature="))]
	empty := sha256.Sum256(nil)
	canonical := strings.Join([]string{"GET", "/mqtt", signed, "host:" + r.Host + "\n", "host",
		hex.EncodeToString(empty[:])}, "\n")
	f.mu.Lock()
	account, kind := f.caller(credential[0])
	f.mu.Unlock()
	if account == nil || kind != "1" || query.Get("X-Amz-Signature") != sigV4(canonical, credential[0], stamp) ||
		query.Get("X-Amz-Security-Token") != "ST-"+credential[0] {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	upgrader := websocket.Upgrader{Subprotocols: []string{"mqtt"}}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	var buffer []byte
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		buffer = append(buffer, data...)
		for {
			kind, body, rest, ok := split(buffer)
			if !ok {
				break
			}
			buffer = rest
			switch kind >> 4 {
			case 1:
				conn.WriteMessage(websocket.BinaryMessage, []byte{0x20, 0x02, 0x00, 0x00})
			case 8:
				conn.WriteMessage(websocket.BinaryMessage, []byte{0x90, 0x03, body[0], body[1], 0x00})
			case 3:
				if reply := f.command(body, account); reply != nil {
					conn.WriteMessage(websocket.BinaryMessage, reply)
				}
			case 14:
				return
			}
		}
	}
}

// command applies a PUBLISH body as the camera would and gives the reply packet.
func (f *Cloud) command(body []byte, account *user) []byte {
	length := int(binary.BigEndian.Uint16(body))
	topic := string(body[2 : 2+length])
	var envelope struct {
		MessageID string         `json:"messageId"`
		Payload   map[string]any `json:"payload"`
	}
	if json.Unmarshal(body[2+length:], &envelope) != nil {
		return nil
	}
	parts := strings.Split(topic, "/")
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(parts) == 3 && parts[0] == "sc" && parts[2] == "play" {
		return f.play(parts[1], envelope.MessageID, envelope.Payload, account)
	}
	if len(parts) != 3 || parts[0] != "dc" {
		return nil
	}
	c := f.cameras[parts[1]]
	if c == nil || !c.visible(account) || envelope.Payload["token"] != c.reported["localKey"] {
		return nil
	}
	c.commands = append(c.commands, Published{Topic: topic, Payload: envelope.Payload})
	if device := c.device; device != nil {
		defer func() {
			f.changed(c)
			f.queue(func() { device.Command(parts[2], envelope.Payload) })

		}()
	}

	var reply map[string]any
	switch parts[2] {
	case "control":
		for _, key := range []string{"sleep", "light"} {
			if value, ok := envelope.Payload[key]; ok {
				c.reported[key] = value
			}
		}
		if ring, ok := envelope.Payload["buzzer_ring"].(map[string]any); ok {
			c.reported["buzzer_ring"] = ring["on"]
		}
	case "wifilist":
		reply = map[string]any{"wifilist": f.WiFiNetworks}
	case "sysupgrade":
		reply = map[string]any{}
		c.reported["upgradeState"] = 1
	}
	if reply == nil {
		return nil
	}
	return publish("cd/"+strings.ToLower(account.username)+"/"+parts[2], envelope.MessageID, reply)
}

// play answers a live ticket request as the cloud does (Real, 2026-12-23);
// called with mu held.
func (f *Cloud) play(target, messageID string, payload map[string]any, account *user) []byte {
	username := strings.ToLower(account.username)
	serial, _ := payload["serialNumber"].(string)
	c := f.cameras[serial]
	if c == nil || !c.visible(account) || target != username+"_"+serial || payload["username"] != username ||
		payload["provider"] != "NV_RELAY" {
		return nil
	}
	tickets := []any{}
	if c.relay != nil {
		address, ticket := c.relay()
		host, port, _ := net.SplitHostPort(address)
		number, _ := strconv.Atoi(port)
		tickets = append(tickets, map[string]any{"address": host, "port": number - 1, "sslPort": number, "ticket": ticket, "type": 3})
	}
	return publish("cs/"+username+"/play", messageID,
		map[string]any{"callType": 0, "serialNumber": serial, "param": tickets, "provider": "NV_RELAY"})
}

// publish is the PUBLISH packet of a reply.
func publish(topic, replyTo string, payload map[string]any) []byte {
	data, _ := json.Marshal(map[string]any{"replyTo": replyTo, "payload": payload})
	packet := binary.BigEndian.AppendUint16(nil, uint16(len(topic)))
	packet = append(append(packet, topic...), data...)
	return append(append([]byte{0x30}, remaining(len(packet))...), packet...)
}

func split(data []byte) (byte, []byte, []byte, bool) {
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

func remaining(length int) []byte {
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

// merge copies patch into target, object by object, as a shadow update does.
func merge(target, patch map[string]any) {
	for key, value := range patch {
		if object, ok := value.(map[string]any); ok {
			existing, ok := target[key].(map[string]any)
			if !ok {
				existing = map[string]any{}
				target[key] = existing
			}
			merge(existing, object)
			continue
		}
		target[key] = value
	}
}

func setPath(target map[string]any, path string, value any) {
	keys := strings.Split(path, ".")
	for _, key := range keys[:len(keys)-1] {
		next, ok := target[key].(map[string]any)
		if !ok {
			next = map[string]any{}
			target[key] = next
		}
		target = next
	}
	target[keys[len(keys)-1]] = value
}

func clone(source map[string]any) map[string]any {
	copied := maps.Clone(source)
	for key, value := range copied {
		if object, ok := value.(map[string]any); ok {
			copied[key] = clone(object)
		}
	}
	return copied
}
