// Package cloud speaks to the Netvue cloud the way the Netvue app does: REST
// requests signed with nvs1, the camera's AWS IoT shadow signed with SigV4, and
// one-shot MQTT commands (docs/netvue-cloud.md). It is optional: only a
// relay camera's video depends on it.
package cloud

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AppUCID is the Netvue app's client id (UNIQUE_CLIENT_APP_ID in its
// manifest, APK), sent by every request. A sign-up with a random one got
// ret 35, ERR_CLIENT_NOT_EXISTS in the APK, before its e-mail was checked
// (Real, 2026-12-23); the only sign-up accepted sent this one (Real).
const AppUCID = "f57ad0e472"

// Account is what the bridge keeps of a Netvue account. The MD5 of the
// password is what the login sends: it is equivalent to the password.
type Account struct {
	Email       string `json:"email"`
	PasswordMD5 string `json:"password_md5"`
	// UDID identifies the client's device; the cloud accepts a random one
	// (Real, 2026-12-22).
	UDID string `json:"udid"`
}

// NewAccount keeps the password's MD5 and draws the device id.
func NewAccount(email, password string) Account {
	sum := md5.Sum([]byte(password))
	return Account{Email: email, PasswordMD5: hex.EncodeToString(sum[:]), UDID: randomHex(16)}
}

// Endpoints are the cloud's REST hosts.
type Endpoints struct {
	API2, Local string
}

var ProductionEndpoints = Endpoints{API2: "https://api2.nvts.co", Local: "https://localweb.nvts.co"}

var (
	// ErrLoginRefused: wrong e-mail or password.
	ErrLoginRefused = errors.New("Netvue login refused")
	// ErrForbidden: the account may not do this, or the camera is not on it.
	ErrForbidden = errors.New("refused by the Netvue cloud")
	// ErrUnavailable: the cloud did not answer, or failed.
	ErrUnavailable = errors.New("Netvue cloud unavailable")
	// ErrAccountExists: a sign-up whose e-mail already has an account.
	ErrAccountExists = errors.New("a Netvue account already has this e-mail")
	// ErrSignUpRefused: the cloud answered a sign-up with another refusal.
	ErrSignUpRefused = errors.New("Netvue cloud refused the sign-up")
	// ErrNoAccount: a password reset for an e-mail without an account.
	ErrNoAccount = errors.New("no Netvue account has this e-mail")
	// ErrNoSuchUser: no account has the user name or e-mail shared with.
	ErrNoSuchUser = errors.New("no such Netvue user")
	// ErrAlreadyShared: the camera is already shared with this user.
	ErrAlreadyShared = errors.New("the camera is already shared with this user")
	// ErrOwnAccount: sharing a camera with its owner.
	ErrOwnAccount = errors.New("the camera belongs to this user")
	// ErrUnknownShare: a share that no longer exists, stopped elsewhere.
	ErrUnknownShare = errors.New("no such Netvue share")
)

// apiError is a reply other than 200 or 204, with the cloud's {"ret","msg"}.
type apiError struct {
	status, ret int
	msg         string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("Netvue cloud: HTTP %d, ret %d", e.status, e.ret)
}

func (e *apiError) Is(target error) bool {
	switch target {
	case ErrForbidden:
		return e.status == http.StatusForbidden || e.ret == 12 || e.ret == 13 || e.ret == 14
	case ErrUnavailable:
		return e.status >= 500
	}
	return false
}

// Client is safe for concurrent use; it logs in on the first request.
type Client struct {
	account   Account
	endpoints Endpoints
	http      *http.Client

	// authMu serializes logins and token refreshes.
	authMu sync.Mutex
	mu     sync.Mutex
	// offset is the server's time minus ours (ret 84).
	offset       time.Duration
	userID       string
	token        string
	refreshToken string
	username     string
	local        string
	credentials  map[credentialsKey]Credentials
	// now dates the credentials' expiry; tests move it.
	now func() time.Time
	// bindRetryDelay spaces the binding's attempts, 2 s as in the app.
	bindRetryDelay time.Duration
}

func NewClient(account Account, endpoints Endpoints, httpClient *http.Client) *Client {
	return &Client{account: account, endpoints: endpoints, http: httpClient, local: endpoints.Local,
		credentials: make(map[credentialsKey]Credentials), now: time.Now, bindRetryDelay: 2 * time.Second}
}

// Email is the account's e-mail, set once at creation.
func (c *Client) Email() string { return c.account.Email }

// Username is the login reply's user name (not the e-mail), empty before the login.
func (c *Client) Username() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.username
}

// Login logs in again even when logged in.
func (c *Client) Login(ctx context.Context) error {
	c.authMu.Lock()
	defer c.authMu.Unlock()
	return c.loginLocked(ctx)
}

func (c *Client) loginLocked(ctx context.Context) error {
	var reply struct {
		UserID        json.RawMessage `json:"userId"`
		Token         string          `json:"token"`
		RefreshToken  string          `json:"refreshToken"`
		Username      string          `json:"username"`
		LocalEndpoint string          `json:"localEndpoint"`
	}
	body := map[string]string{"username": c.account.Email, "password": c.account.PasswordMD5}
	err := c.sendUnsigned(ctx, c.endpoints.API2+"/users/login", body, &reply)
	var api *apiError
	// Too many requests says nothing of the password.
	if errors.As(err, &api) && api.status < 500 && api.status != http.StatusTooManyRequests && api.ret != 84 {
		return fmt.Errorf("%w (HTTP %d, ret %d)", ErrLoginRefused, api.status, api.ret)
	}
	if err != nil {
		return err
	}
	userID := strings.Trim(string(reply.UserID), `"`)
	if userID == "" || reply.Token == "" {
		return fmt.Errorf("%w: login reply without user or token", ErrUnavailable)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.userID, c.token, c.refreshToken, c.username = userID, reply.Token, reply.RefreshToken, reply.Username
	if reply.LocalEndpoint != "" {
		c.local = strings.TrimSuffix(reply.LocalEndpoint, "/")
	}
	return nil
}

// SignUp creates the account on the Netvue cloud; Login works at once (Real).
func (c *Client) SignUp(ctx context.Context, locale string) error {
	body := map[string]string{"email": c.account.Email, "locale": locale, "password": c.account.PasswordMD5, "phone": ""}
	err := c.sendUnsigned(ctx, c.endpoints.Local+"/v1/users/v4", body, nil)
	var api *apiError
	// 3 user name taken, 4 e-mail taken, 5 user name and password do not
	// match: the app sends the user to its sign-in for all three (APK).
	if errors.As(err, &api) && (api.ret == 3 || api.ret == 4 || api.ret == 5) {
		return fmt.Errorf("%w (ret %d)", ErrAccountExists, api.ret)
	}
	// Any other answer of the cloud that is not an outage: trying again as
	// it is would be refused again.
	if errors.As(err, &api) && api.status < 500 && api.status != http.StatusTooManyRequests {
		return fmt.Errorf("%w (HTTP %d, ret %d)", ErrSignUpRefused, api.status, api.ret)
	}
	return err
}

// ResetPassword asks Netvue to e-mail the account the link to its own page,
// where a new password is chosen (Real, 2026-12-24): nothing changes before.
func (c *Client) ResetPassword(ctx context.Context) error {
	err := c.sendUnsigned(ctx, c.endpoints.Local+"/v1/user/passreset", map[string]string{"username": c.account.Email}, nil)
	var api *apiError
	switch {
	// "reset too often" (Real): an e-mail left less than a minute ago; the
	// app shows it as sent (APK).
	case errors.As(err, &api) && api.ret == 27:
		return nil
	case errors.As(err, &api) && api.ret == 2:
		return ErrNoAccount
	}
	return err
}

// sendUnsigned is timed too: a wrong clock is fixed and the request replayed once.
func (c *Client) sendUnsigned(ctx context.Context, url string, body, reply any) error {
	err := c.send(ctx, http.MethodPost, url, body, reply, false)
	var api *apiError
	if errors.As(err, &api) && api.ret == 84 && c.resync(api.msg) {
		err = c.send(ctx, http.MethodPost, url, body, reply, false)
	}
	return err
}

func (c *Client) loggedIn() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.token != ""
}

func (c *Client) ensureLogin(ctx context.Context) error {
	if c.loggedIn() {
		return nil
	}
	c.authMu.Lock()
	defer c.authMu.Unlock()
	if c.loggedIn() {
		return nil
	}
	return c.loginLocked(ctx)
}

// localURL is path on the account's local host, known once logged in.
func (c *Client) localURL(path string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.local + path
}

// refresh renews the token, signed with the old one; an invalid refresh
// token logs in again.
func (c *Client) refresh(ctx context.Context) error {
	c.authMu.Lock()
	defer c.authMu.Unlock()
	c.mu.Lock()
	body := map[string]string{"token": c.token, "refreshToken": c.refreshToken}
	c.mu.Unlock()
	var reply struct{ Token, RefreshToken string }
	err := c.send(ctx, http.MethodPost, c.localURL("/v1/auth/refreshtoken"), body, &reply, true)
	if err != nil || reply.Token == "" {
		var api *apiError
		if err == nil || errors.As(err, &api) && api.status < 500 {
			return c.loginLocked(ctx)
		}
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token, c.refreshToken = reply.Token, reply.RefreshToken
	return nil
}

// do sends a signed request, logging in first if needed. A wrong clock, an
// expired token or an invalid refresh token are each fixed and replayed once.
func (c *Client) do(ctx context.Context, method, url string, body, reply any) error {
	if err := c.ensureLogin(ctx); err != nil {
		return err
	}
	skewed, renewed := false, false
	for {
		err := c.send(ctx, method, url, body, reply, true)
		var api *apiError
		if !errors.As(err, &api) {
			return err
		}
		switch {
		case api.ret == 84 && !skewed:
			skewed = true
			if !c.resync(api.msg) {
				return err
			}
		case (api.ret == 73 || api.ret == 113) && !renewed:
			renewed = true
			if err := c.refresh(ctx); err != nil {
				return err
			}
		case (api.ret == 117 || api.ret == 118 || api.ret == 128) && !renewed:
			renewed = true
			if err := c.Login(ctx); err != nil {
				return err
			}
		default:
			return err
		}
	}
}

// resync takes the server's time from a ret 84 message, {"time": ms}.
func (c *Client) resync(msg string) bool {
	decoder := json.NewDecoder(strings.NewReader(msg))
	decoder.UseNumber()
	var payload struct{ Time any }
	if decoder.Decode(&payload) != nil {
		return false
	}
	var ms int64
	switch value := payload.Time.(type) {
	case json.Number:
		parsed, err := value.Int64()
		if err != nil {
			return false
		}
		ms = parsed
	case string:
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return false
		}
		ms = parsed
	default:
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.offset = time.Until(time.UnixMilli(ms))
	return true
}

// maxReply bounds what is read of a reply; the camera list is far smaller.
const maxReply = 4 << 20

func (c *Client) send(ctx context.Context, method, url string, body, reply any, signed bool) error {
	var payload io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, url, payload)
	if err != nil {
		return err
	}
	c.mu.Lock()
	now := strconv.FormatInt(time.Now().Add(c.offset).UnixMilli(), 10)
	userID, token := c.userID, c.token
	c.mu.Unlock()
	header := request.Header
	header.Set("x-nvs-ucid", AppUCID)
	header.Set("x-nvs-udid", c.account.UDID)
	header.Set("x-nvs-uuid", randomUUID())
	header.Set("x-nvs-time", now)
	header.Set("x-nvs-version", `{"signature":2}`)
	header.Set("Content-Type", "application/json")
	header.Set("Accept", "application/json")
	if signed {
		header.Set("x-nvs-userid", userID)
		header.Set("x-nvs-signature", signature(AppUCID, c.account.UDID, userID, token, now))
	}
	return c.exchange(request, reply)
}

// exchange sends a request and decodes its JSON reply; other than 200 or 204
// is an apiError, with the cloud's ret when it gives one.
func (c *Client) exchange(request *http.Request, reply any) error {
	response, err := c.http.Do(request)
	if err != nil {
		return unavailable("request", err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxReply))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusNoContent {
		failure := &apiError{status: response.StatusCode}
		var detail struct {
			Ret int    `json:"ret"`
			Msg string `json:"msg"`
		}
		if json.Unmarshal(data, &detail) == nil {
			failure.ret, failure.msg = detail.Ret, detail.Msg
		}
		return failure
	}
	if reply == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, reply); err != nil {
		return fmt.Errorf("%w: unexpected reply: %v", ErrUnavailable, err)
	}
	return nil
}

// unavailable wraps a transport failure without the request URL, which
// holds serials and IDs, or, presigned, AWS credentials.
func unavailable(step string, err error) error {
	var urlError *url.Error
	if errors.As(err, &urlError) {
		err = urlError.Err
	}
	return fmt.Errorf("%w: %s: %w", ErrUnavailable, step, err)
}

// signature is nvs1: a chain of HMAC-SHA256 whose secret is the user's token.
// Neither the method, the path nor the body is signed.
func signature(ucid, udid, userID, token, now string) string {
	key := hmacHex(ucid, "nvs1"+token)
	key = hmacHex(udid, key)
	key = hmacHex(userID, key)
	key = hmacHex(now, key)
	return hmacHex("nvs1_request", key)
}

func hmacHex(message, key string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(message))
	return hex.EncodeToString(mac.Sum(nil))
}

func randomHex(bytes int) string {
	data := make([]byte, bytes)
	_, _ = rand.Read(data)
	return hex.EncodeToString(data)
}

func randomUUID() string {
	data := make([]byte, 16)
	_, _ = rand.Read(data)
	data[6] = data[6]&0x0f | 0x40
	data[8] = data[8]&0x3f | 0x80
	text := hex.EncodeToString(data)
	return text[:8] + "-" + text[8:12] + "-" + text[12:16] + "-" + text[16:20] + "-" + text[20:]
}
