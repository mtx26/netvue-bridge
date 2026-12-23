package manager

import (
	"context"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mtx26/netvue-bridge/internal/cloud"
)

const webTestToken = "0123456789abcdef-token"

// webClient sends requests as the interface's script does, with its cookie.
type webClient struct {
	t       *testing.T
	handler http.Handler
	cookie  string
}

// do sends the request from the interface's page, or from another site's.
func (client *webClient) do(method, path, body string, crossSite bool) *httptest.ResponseRecorder {
	client.t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Host = "127.0.0.1:8765"
	if crossSite {
		request.Header.Set("Sec-Fetch-Site", "cross-site")
	}
	if client.cookie != "" {
		request.AddCookie(&http.Cookie{Name: sessionCookie, Value: client.cookie})
	}
	response := httptest.NewRecorder()
	client.handler.ServeHTTP(response, request)
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == sessionCookie {
			client.cookie = cookie.Value
			if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
				client.t.Errorf("session cookie %+v: not HttpOnly and SameSite=Strict", cookie)
			}
		}
	}
	return response
}

func (client *webClient) want(method, path, body string, crossSite bool, want int) {
	client.t.Helper()
	if response := client.do(method, path, body, crossSite); response.Code != want {
		client.t.Fatalf("%s %s: status %d, want %d (%s)", method, path, response.Code, want, response.Body)
	}
}

func newWebTest(t *testing.T, file string, api http.Handler) *webClient {
	t.Helper()
	auth, err := newWebAuth(file, webTestToken)
	if err != nil {
		t.Fatal(err)
	}
	return &webClient{t: t, handler: auth.Handler(api)}
}

func TestWebAdministratorSetupLoginLogoutAndPassword(t *testing.T) {
	file := filepath.Join(t.TempDir(), "admin.json")
	api := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	client := newWebTest(t, file, api)
	if body := client.do("GET", "/ui/session", "", false).Body.String(); !strings.Contains(body, `"setup":true,"token_required":true`) {
		t.Fatalf("session before setup = %s", body)
	}
	client.want("GET", "/", "", false, http.StatusOK)
	// The setup proves access to the bridge's token file; another site cannot send it.
	client.want("POST", "/ui/setup", `{"password":"long enough","api_token":"`+webTestToken+`"}`, true, http.StatusForbidden)
	client.want("POST", "/ui/setup", `{"password":"long enough","api_token":"wrong"}`, false, http.StatusUnauthorized)
	client.want("POST", "/ui/setup", `{"password":"short","api_token":"`+webTestToken+`"}`, false, http.StatusBadRequest)
	client.want("GET", "/api/v1/status", "", false, http.StatusUnauthorized)
	client.want("POST", "/ui/setup", `{"password":"long enough","api_token":"`+webTestToken+`"}`, false, http.StatusNoContent)
	client.want("GET", "/api/v1/status", "", false, http.StatusOK)
	if body := client.do("GET", "/ui/session", "", false).Body.String(); !strings.Contains(body, `"rtsp_password":"`+RTSPPassword(webTestToken)+`"`) {
		t.Fatalf("session of the administrator = %s", body)
	}
	// A change from another site's page is refused, even with the session cookie.
	client.want("DELETE", "/api/v1/cameras/192.168.10.3", "", true, http.StatusForbidden)
	client.want("DELETE", "/api/v1/cameras/192.168.10.3", "", false, http.StatusOK)
	client.want("POST", "/ui/setup", `{"password":"another one","api_token":"`+webTestToken+`"}`, false, http.StatusConflict)

	saved, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(file); info.Mode().Perm() != 0o600 || strings.Contains(string(saved), "long enough") {
		t.Fatalf("admin file: mode %v, content %s", info.Mode().Perm(), saved)
	}

	client.want("POST", "/ui/logout", "", false, http.StatusNoContent)
	client.want("GET", "/api/v1/status", "", false, http.StatusUnauthorized)
	client.want("GET", "/api/v1/cameras/192.168.10.3/live.mp4", "", false, http.StatusUnauthorized)
	client.want("POST", "/ui/login", `{"password":"wrong password"}`, false, http.StatusUnauthorized)
	client.want("POST", "/ui/login", `{"password":"long enough"}`, false, http.StatusNoContent)
	other := &webClient{t: t, handler: client.handler}
	other.want("POST", "/ui/login", `{"password":"long enough"}`, false, http.StatusNoContent)

	// A new password closes every other session.
	client.want("POST", "/ui/password", `{"password":"wrong password","new_password":"brand new one"}`, false, http.StatusUnauthorized)
	client.want("POST", "/ui/password", `{"password":"long enough","new_password":"brand new one"}`, false, http.StatusNoContent)
	client.want("GET", "/api/v1/status", "", false, http.StatusOK)
	other.want("GET", "/api/v1/status", "", false, http.StatusUnauthorized)

	// The account survives a restart; the sessions do not.
	restarted := newWebTest(t, file, api)
	restarted.cookie = client.cookie
	restarted.want("GET", "/api/v1/status", "", false, http.StatusUnauthorized)
	restarted.want("POST", "/ui/login", `{"password":"long enough"}`, false, http.StatusUnauthorized)
	restarted.want("POST", "/ui/login", `{"password":"brand new one"}`, false, http.StatusNoContent)
	// The API token still works.
	request := httptest.NewRequest("GET", "/api/v1/status", nil)
	request.Header.Set("Authorization", "Bearer "+webTestToken)
	response := httptest.NewRecorder()
	restarted.handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("API with token: %d", response.Code)
	}
}

func TestWebInterfaceNeedsTheSavedCameras(t *testing.T) {
	client := newWebTest(t, "", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	client.want("GET", "/", "", false, http.StatusNotFound)
	client.want("POST", "/ui/setup", `{"password":"long enough","api_token":"`+webTestToken+`"}`, false, http.StatusNotFound)
	if _, err := newWebAuth(filepath.Join(t.TempDir(), "missing", "admin.json"), ""); err != nil {
		t.Fatalf("absent administrator: %v", err)
	}
	broken := filepath.Join(t.TempDir(), "admin.json")
	if err := os.WriteFile(broken, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newWebAuth(broken, ""); err == nil {
		t.Fatal("unreadable administrator file accepted")
	}
}

func TestWebInterfaceChangesEveryCamera(t *testing.T) {
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	})
	manager.camerasFile = filepath.Join(t.TempDir(), "cameras.json")
	// Added by Home Assistant through the API: one list, no owner.
	if _, _, err := manager.AddCamera("192.168.10.3", "ha_camera", ""); err != nil {
		t.Fatal(err)
	}
	client := newWebTest(t, filepath.Join(t.TempDir(), "admin.json"), manager.Handler())
	client.want("POST", "/ui/setup", `{"password":"long enough","api_token":"`+webTestToken+`"}`, false, http.StatusNoContent)
	client.want("PATCH", "/api/v1/cameras/192.168.10.3", `{"host":"192.168.10.4","quality":"sd","name":"Garage"}`,
		false, http.StatusOK)
	camera, found := manager.Camera("192.168.10.4")
	if !found || camera.StreamName != "ha_camera" || camera.Quality != qualitySD || camera.Name != "Garage" {
		t.Fatalf("changed camera = %+v", camera)
	}
	client.want("POST", "/api/v1/cameras/192.168.10.4/stop", "", false, http.StatusOK)
	client.want("POST", "/api/v1/cameras/192.168.10.4/start", "", false, http.StatusAccepted)
	status := client.do("GET", "/api/v1/status", "", false)
	saved, _ := os.ReadFile(manager.camerasFile)
	if strings.Contains(status.Body.String(), "managed_by") || strings.Contains(string(saved), "managed_by") ||
		!strings.Contains(string(saved), `"name":"Garage"`) {
		t.Fatalf("status = %s, saved cameras = %s", status.Body, saved)
	}
	client.want("DELETE", "/api/v1/cameras/192.168.10.4", "", false, http.StatusOK)
}

// fakeFFmpeg records its arguments, then runs script (sh).
func fakeFFmpeg(t *testing.T, manager *Manager, script string) (arguments string) {
	t.Helper()
	directory := t.TempDir()
	arguments = filepath.Join(directory, "arguments")
	path := filepath.Join(directory, "ffmpeg")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho \"$@\" > "+arguments+"\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	manager.ffmpegPath = func() (string, error) { return path, nil }
	return arguments
}

func TestWebLiveViewStreamsTheRTSPStreamAsMP4UntilTheBrowserLeaves(t *testing.T) {
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	})
	if _, _, err := manager.AddCamera("192.168.10.3", "garden", ""); err != nil {
		t.Fatal(err)
	}
	manager.cameras["192.168.10.3"].subStream = &subStreamHealth{}
	arguments := fakeFFmpeg(t, manager, "printf mp4; exec sleep 30")
	server := httptest.NewServer(manager.Handler())
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	request, _ := http.NewRequestWithContext(ctx, "GET", server.URL+"/api/v1/cameras/192.168.10.3/live.mp4?quality=sd", nil)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	start := make([]byte, 3)
	if _, err := io.ReadFull(response.Body, start); err != nil || string(start) != "mp4" ||
		response.Header.Get("Content-Type") != "video/mp4" {
		t.Fatalf("live view: %q, %v, %v", start, err, response.Header)
	}
	used, _ := os.ReadFile(arguments)
	if !strings.Contains(string(used), "-i rtsp://127.0.0.1:8554/garden_sd -c copy") {
		t.Fatalf("FFmpeg arguments: %s", used)
	}
	// Leaving the view stops FFmpeg and frees its place.
	cancel()
	response.Body.Close()
	deadline := time.Now().Add(5 * time.Second)
	for len(manager.liveViewers) > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(manager.liveViewers) > 0 {
		t.Fatal("live view still running after the browser left")
	}

	// Without the stream (lost, or not published yet): an error, not an empty video.
	fakeFFmpeg(t, manager, "echo 'method DESCRIBE failed: 404 Not Found' >&2; exit 1")
	result := httptest.NewRecorder()
	manager.Handler().ServeHTTP(result, httptest.NewRequest("GET", "/api/v1/cameras/192.168.10.3/live.mp4", nil))
	if result.Code != http.StatusBadGateway || !strings.Contains(result.Body.String(), "404 Not Found") {
		t.Fatalf("lost stream: %d %s", result.Code, result.Body)
	}
	request2 := httptest.NewRequest("GET", "/api/v1/cameras/192.168.10.4/live.mp4", nil)
	result = httptest.NewRecorder()
	manager.Handler().ServeHTTP(result, request2)
	if result.Code != http.StatusNotFound {
		t.Fatalf("unknown camera: %d", result.Code)
	}
	for range cap(manager.liveViewers) {
		manager.liveViewers <- struct{}{}
	}
	result = httptest.NewRecorder()
	manager.Handler().ServeHTTP(result, httptest.NewRequest("GET", "/api/v1/cameras/192.168.10.3/live.mp4", nil))
	if result.Code != http.StatusServiceUnavailable {
		t.Fatalf("live views beyond the limit: %d", result.Code)
	}
}

func TestWebStillIsOneJPEGFrameOfTheLightestRunningStream(t *testing.T) {
	manager := newTestManager(t, func(ctx context.Context, _, _, _ string) error {
		<-ctx.Done()
		return nil
	})
	if _, _, err := manager.AddCamera("192.168.10.3", "garden", ""); err != nil {
		t.Fatal(err)
	}
	still := func(host string) *httptest.ResponseRecorder {
		result := httptest.NewRecorder()
		manager.Handler().ServeHTTP(result, httptest.NewRequest("GET", "/api/v1/cameras/"+host+"/still.jpg", nil))
		return result
	}
	arguments := fakeFFmpeg(t, manager, "printf jpeg")
	result := still("192.168.10.3")
	used, _ := os.ReadFile(arguments)
	if result.Code != http.StatusOK || result.Body.String() != "jpeg" ||
		result.Header().Get("Content-Type") != "image/jpeg" || result.Header().Get("Cache-Control") != "no-store" ||
		!strings.Contains(string(used), "-i rtsp://127.0.0.1:8554/garden ") || !strings.Contains(string(used), "-frames:v 1") {
		t.Fatalf("still: %d %q %v, FFmpeg arguments: %s", result.Code, result.Body, result.Header(), used)
	}
	// The sub-stream, lighter to decode, once it sends frames.
	manager.mu.Lock()
	manager.cameras["192.168.10.3"].subStream = &subStreamHealth{}
	manager.mu.Unlock()
	if result = still("192.168.10.3"); result.Code != http.StatusOK {
		t.Fatalf("still while the sub-stream connects: %d %s", result.Code, result.Body)
	}
	if used, _ = os.ReadFile(arguments); !strings.Contains(string(used), "-i rtsp://127.0.0.1:8554/garden ") {
		t.Fatalf("FFmpeg arguments while the sub-stream connects: %s", used)
	}
	manager.mu.Lock()
	manager.cameras["192.168.10.3"].subStream = &subStreamHealth{lastFrame: time.Now()}
	manager.mu.Unlock()
	if camera, _ := manager.Camera("192.168.10.3"); camera.SubStream == nil || camera.SubStream.State != stateLive {
		t.Fatalf("sub-stream: %+v", camera.SubStream)
	}
	if result = still("192.168.10.3"); result.Code != http.StatusOK {
		t.Fatalf("still of the sub-stream: %d %s", result.Code, result.Body)
	}
	if used, _ = os.ReadFile(arguments); !strings.Contains(string(used), "-i rtsp://127.0.0.1:8554/garden_sd ") {
		t.Fatalf("FFmpeg arguments: %s", used)
	}

	// No frame: an error, not an empty image.
	for script, want := range map[string]string{
		"echo 'method DESCRIBE failed: 404 Not Found' >&2; exit 1": "404 Not Found",
		"exit 0": "still unavailable",
	} {
		fakeFFmpeg(t, manager, script)
		if result = still("192.168.10.3"); result.Code != http.StatusBadGateway || !strings.Contains(result.Body.String(), want) {
			t.Fatalf("%s: %d %s", script, result.Code, result.Body)
		}
	}
	if result = still("192.168.10.4"); result.Code != http.StatusNotFound {
		t.Fatalf("unknown camera: %d", result.Code)
	}

	// One still at a time: the others wait for their turn.
	fakeFFmpeg(t, manager, "printf jpeg")
	manager.stills <- struct{}{}
	done := make(chan *httptest.ResponseRecorder)
	go func() { done <- still("192.168.10.3") }()
	select {
	case result = <-done:
		t.Fatalf("still taken during another one: %d", result.Code)
	case <-time.After(200 * time.Millisecond):
	}
	<-manager.stills
	if result = <-done; result.Code != http.StatusOK {
		t.Fatalf("still after its turn: %d %s", result.Code, result.Body)
	}
}

func TestWebAccountWithoutATokenGuardsTheVideoOnly(t *testing.T) {
	auth, err := newWebAuth(filepath.Join(t.TempDir(), "admin.json"), "")
	if err != nil {
		t.Fatal(err)
	}
	client := &webClient{t: t, handler: auth.Handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))}
	client.want("POST", "/ui/setup", `{"password":"long enough"}`, false, http.StatusNoContent)
	client.want("POST", "/ui/logout", "", false, http.StatusNoContent)
	// The loopback API stays open to Home Assistant and Frigate, without a token...
	client.want("GET", "/api/v1/status", "", false, http.StatusOK)
	client.want("DELETE", "/api/v1/cameras/192.168.10.3", "", false, http.StatusOK)
	// ...but not to other sites' pages, nor is the live view.
	client.want("DELETE", "/api/v1/cameras/192.168.10.3", "", true, http.StatusForbidden)
	client.want("GET", "/api/v1/cameras/192.168.10.3/live.mp4", "", false, http.StatusUnauthorized)
	client.want("GET", "/api/v1/cameras/192.168.10.3/still.jpg", "", false, http.StatusUnauthorized)
	client.want("POST", "/ui/login", `{"password":"long enough"}`, false, http.StatusNoContent)
	client.want("GET", "/api/v1/cameras/192.168.10.3/live.mp4", "", false, http.StatusOK)
	client.want("GET", "/api/v1/cameras/192.168.10.3/still.jpg", "", false, http.StatusOK)
	// Only the loopback's names: another one may be DNS rebinding.
	for host, want := range map[string]int{
		"127.0.0.1:8765": http.StatusOK, "localhost:8765": http.StatusOK, "[::1]:8765": http.StatusOK,
		"localhost": http.StatusOK, "attacker.example:8765": http.StatusMisdirectedRequest,
		"192.168.10.2:8765": http.StatusMisdirectedRequest, "": http.StatusMisdirectedRequest,
	} {
		request := httptest.NewRequest("GET", "/api/v1/status", nil)
		request.Host = host
		response := httptest.NewRecorder()
		client.handler.ServeHTTP(response, request)
		if response.Code != want {
			t.Errorf("Host %q: status %d, want %d", host, response.Code, want)
		}
	}
}

// Each password check is logged with the client's address, never the password.
func TestWebLogsLoginsAndRefusals(t *testing.T) {
	var logs lockedBuffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	api := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	client := newWebTest(t, filepath.Join(t.TempDir(), "admin.json"), api)
	client.want("POST", "/ui/setup", `{"password":"long enough","api_token":"wrong"}`, false, http.StatusUnauthorized)
	client.want("POST", "/ui/setup", `{"password":"long enough","api_token":"`+webTestToken+`"}`, false, http.StatusNoContent)
	client.want("POST", "/ui/login", `{"password":"guess-1234"}`, false, http.StatusUnauthorized)
	client.want("POST", "/ui/login", `{"password":"long enough"}`, false, http.StatusNoContent)
	client.want("POST", "/ui/password", `{"password":"bad guess","new_password":"another one"}`, false, http.StatusUnauthorized)
	got := logs.String()
	for _, want := range []string{
		`msg="Web setup refused: wrong API token" client=192.0.2.1`,
		`msg="Web administrator created" client=192.0.2.1`,
		`msg="Web login refused: wrong password" client=192.0.2.1`,
		`msg="Web login" client=192.0.2.1`,
		`msg="Web password change refused: wrong password" client=192.0.2.1`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("logs lack %q:\n%s", want, got)
		}
	}
	for _, secret := range []string{"long enough", "guess-1234", "bad guess", webTestToken} {
		if strings.Contains(got, secret) {
			t.Errorf("logs hold a secret %q", secret)
		}
	}
}

// fastAdmin saves an administrator whose password is hashed with a single
// PBKDF2 iteration, so that a test can log in many times; it returns the file.
func fastAdmin(t *testing.T, password string) string {
	t.Helper()
	salt := []byte("0123456789abcdef")
	key, err := pbkdf2.Key(sha256.New, password, salt, 1, sha256.Size)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(adminPassword{Salt: hex.EncodeToString(salt), Hash: hex.EncodeToString(key), Iterations: 1})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "admin.json")
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestWebLoginBeyondTheSessionLimitClosesTheOldestSession(t *testing.T) {
	api := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	oldest := newWebTest(t, fastAdmin(t, "long enough"), api)
	oldest.want("POST", "/ui/login", `{"password":"long enough"}`, false, http.StatusNoContent)
	time.Sleep(time.Millisecond) // strictly the oldest session
	var newer []*webClient
	for range maxSessions {
		client := &webClient{t: t, handler: oldest.handler}
		client.want("POST", "/ui/login", `{"password":"long enough"}`, false, http.StatusNoContent)
		newer = append(newer, client)
	}
	oldest.want("GET", "/api/v1/status", "", false, http.StatusUnauthorized)
	for _, client := range newer {
		client.want("GET", "/api/v1/status", "", false, http.StatusOK)
	}
}

// One password check at a time: guesses sent meanwhile get 429, with no check.
func TestWebPasswordCheckDuringAnotherGets429(t *testing.T) {
	auth, err := newWebAuth(fastAdmin(t, "long enough"), webTestToken)
	if err != nil {
		t.Fatal(err)
	}
	client := &webClient{t: t, handler: auth.Handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))}
	auth.checking.Lock() // another check in progress
	client.want("POST", "/ui/login", `{"password":"wrong password"}`, false, http.StatusTooManyRequests)
	client.want("POST", "/ui/login", `{"password":"long enough"}`, false, http.StatusTooManyRequests)
	auth.checking.Unlock()
	client.want("POST", "/ui/login", `{"password":"wrong password"}`, false, http.StatusUnauthorized)
	client.want("POST", "/ui/login", `{"password":"long enough"}`, false, http.StatusNoContent)
}

func TestWebSessionCookieIsSecureBehindATLSProxy(t *testing.T) {
	auth, err := newWebAuth(fastAdmin(t, "long enough"), webTestToken)
	if err != nil {
		t.Fatal(err)
	}
	handler := auth.Handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	for proto, secure := range map[string]bool{"": false, "http": false, "https": true, "HTTPS": true} {
		request := httptest.NewRequest("POST", "/ui/login", strings.NewReader(`{"password":"long enough"}`))
		if proto != "" {
			request.Header.Set("X-Forwarded-Proto", proto)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		cookies := response.Result().Cookies()
		if response.Code != http.StatusNoContent || len(cookies) != 1 || cookies[0].Secure != secure {
			t.Errorf("X-Forwarded-Proto %q: status %d, cookies %+v; want Secure %v", proto, response.Code, cookies, secure)
		}
	}
}

func TestWebSessionLastsTheConfiguredLifetime(t *testing.T) {
	auth, err := newWebAuth(filepath.Join(t.TempDir(), "admin.json"), webTestToken)
	if err != nil {
		t.Fatal(err)
	}
	auth.sessionLifetime = 2 * time.Hour
	api := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	client := &webClient{t: t, handler: auth.Handler(api)}
	response := client.do("POST", "/ui/setup", `{"password":"long enough","api_token":"`+webTestToken+`"}`, false)
	if cookie := response.Header().Get("Set-Cookie"); !strings.Contains(cookie, "Max-Age=7200") {
		t.Fatalf("session cookie = %q, want Max-Age=7200", cookie)
	}
	client.want("GET", "/api/v1/status", "", false, http.StatusOK)
	auth.mu.Lock()
	for token, expiry := range auth.sessions {
		if left := time.Until(expiry); left <= 2*time.Hour-time.Minute || left > 2*time.Hour {
			t.Errorf("session expires in %v, want 2 h", left)
		}
		auth.sessions[token] = time.Now().Add(-time.Second)
	}
	auth.mu.Unlock()
	client.want("GET", "/api/v1/status", "", false, http.StatusUnauthorized)
}

// The page loads its style and script from the bridge: the CSP allows no
// inline code, so the page must hold none.
func TestWebPageFilesAndContentSecurityPolicy(t *testing.T) {
	client := newWebTest(t, filepath.Join(t.TempDir(), "admin.json"), http.NotFoundHandler())
	page := client.do("GET", "/", "", false)
	for path, kind := range map[string]string{"/": "text/html", "/ui/app.css": "text/css", "/ui/app.js": "text/javascript"} {
		response := client.do("GET", path, "", false)
		policy := response.Header().Get("Content-Security-Policy")
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != kind+"; charset=utf-8" ||
			!strings.HasPrefix(policy, "default-src 'self';") || strings.Contains(policy, "unsafe") || response.Body.Len() == 0 ||
			// The Wi-Fi QR code is shown from a blob URL.
			!strings.Contains(policy, "img-src 'self' blob:") {
			t.Fatalf("GET %s: %d %q, CSP %q", path, response.Code, response.Header().Get("Content-Type"), policy)
		}
		if path != "/" && !strings.Contains(page.Body.String(), `"`+path+`"`) {
			t.Fatalf("the page does not load %s", path)
		}
	}
	html := page.Body.String()
	if strings.Count(html, "<script") != 1 || strings.Contains(html, "<style") || strings.Contains(html, " style=") ||
		strings.Contains(html, " onclick=") {
		t.Fatal("inline script or style in the page, refused by its CSP")
	}
}

func TestWebServesCloudPanel(t *testing.T) {
	client := newWebTest(t, filepath.Join(t.TempDir(), "admin.json"), http.NotFoundHandler())
	html := client.do("GET", "/", "", false).Body.String()
	script := client.do("GET", "/ui/app.js", "", false).Body.String()
	for _, id := range []string{"open-cloud", "cloud-dialog", "accounts", "accounts-error", "add-account",
		"cloud-login-dialog", "cloud-login", "cloud-email", "cloud-password", "cloud-login-error", "new-account",
		"cloud-tabs", "tab-login", "tab-signup", "cloud-signup", "signup-email", "signup-password", "signup-confirm",
		"cloud-signup-error", "menu-sharing", "menu-leave", "share-dialog", "shares", "shares-error", "share-add",
		"share-user", "share-add-error"} {
		if !strings.Contains(html, `id="`+id+`"`) {
			t.Errorf("the page has no #%s", id)
		}
	}
	// Each element the script reaches exists in the page.
	for _, match := range regexp.MustCompile(`\$\("([a-z-]+)"\)`).FindAllStringSubmatch(script, -1) {
		if !strings.Contains(html, `id="`+match[1]+`"`) {
			t.Errorf("app.js uses #%s, absent from the page", match[1])
		}
	}
	if !strings.Contains(script, `"/api/v1/cloud/accounts"`) || !strings.Contains(script, `"/api/v1/cloud/accounts/" + encodeURIComponent(email)`) {
		t.Error("app.js does not add and remove the Netvue accounts")
	}
	for _, path := range []string{`"/api/v1/cloud/signup"`, `"/cloud/shares"`, `"/cloud/leave"`} {
		if !strings.Contains(script, path) {
			t.Errorf("app.js does not call %s", path)
		}
	}
	// Each text of the panel and of the cards, in French and in English.
	for _, key := range []string{"cloudAccounts", "cloudHelp", "cloudLoginHelp", "noAccounts", "accountStates", "ownerOf",
		"sharedWith", "noCamera", "addAccount", "fixPassword", "fixPasswordTitle", "removeAccount", "loginRefused", "cloudUnreachable",
		"removeAccountTitle", "removeAccountText", "cloudEmail", "cloudPassword", "netvueAccount", "accountDefault",
		"boundTo", "owner", "shared",
		"wifi", "firmwareCurrent", "firmwareUpdate",
		"addAccountTitle", "haveAccount", "signupTab", "netvuePasswordRule", "netvueTerms", "signupSubmit", "signupErrors",
		"password_rule", "netvue_account_exists", "netvue_signup_refused", "sharing", "sharingHelp", "noShares", "shareStates", "pauseShare",
		"resumeShare", "stopShare", "shareWith", "shareUser", "share", "shareHint", "stopShareTitle", "stopShareText",
		"stopShareOk", "leaveShare", "leaveShareTitle", "leaveShareText", "shareErrors", "netvue_no_such_user",
		"own_account", "already_shared", "owner_only", "not_shared", "unknown_share", "user_required", "camera_not_served"} {
		if count := len(regexp.MustCompile(`(?m)(^\s+|, |\{ )`+key+`: `).FindAllString(script, -1)); count != 2 {
			t.Errorf("text %s found %d times, want French and English", key, count)
		}
	}
}

func TestWebServesSettingsPanel(t *testing.T) {
	client := newWebTest(t, filepath.Join(t.TempDir(), "admin.json"), http.NotFoundHandler())
	html := client.do("GET", "/", "", false).Body.String()
	script := client.do("GET", "/ui/app.js", "", false).Body.String()
	for _, id := range []string{"menu-settings", "settings-dialog", "settings-title", "settings", "settings-error"} {
		if !strings.Contains(html, `id="`+id+`"`) {
			t.Errorf("the page has no #%s", id)
		}
	}
	if !strings.Contains(script, `"/cloud/settings/"`) {
		t.Error("app.js does not change the camera settings")
	}
	twice := func(pattern, what string) {
		t.Helper()
		if count := len(regexp.MustCompile(pattern).FindAllString(script, -1)); count != 2 {
			t.Errorf("%s found %d times, want French and English", what, count)
		}
	}
	for _, key := range []string{"settings", "settingsHelp", "readOnly", "saving", "notApplied", "ownerOnly", "netvueRefused", "valueRefused", "accountRefused",
		"settingGone", "codecTitle", "codecWarn", "codecOk", "addPeriod", "allDay", "noSchedule", "apply", "groups",
		"settingNames", "optionNames", "days", "seconds"} {
		twice(`(?m)(^\s+|, )`+key+`: `, "text "+key)
	}
	// Each setting the bridge may offer has its name, and each choice its label.
	for _, setting := range cloud.Settings {
		twice(`\b`+setting.Key+`: "`, "name of "+setting.Key)
		if setting.Kind != cloud.KindSelect || regexp.MustCompile(`^\d+$`).MatchString(setting.Options[0]) {
			continue // durations are written by t.seconds
		}
		for _, option := range setting.Options {
			twice(`\b`+setting.Key+`: \{[^}]*\b`+option+`: "`, "label of "+setting.Key+" "+option)
		}
	}
}

func TestWebServesCommandsAndSleep(t *testing.T) {
	client := newWebTest(t, filepath.Join(t.TempDir(), "admin.json"), http.NotFoundHandler())
	html := client.do("GET", "/", "", false).Body.String()
	script := client.do("GET", "/ui/app.js", "", false).Body.String()
	for _, id := range []string{"wifi-dialog", "wifi-title", "wifi-networks", "wifi-password", "wifi-scan", "wifi-join",
		"wifi-error", "wifi-done"} {
		if !strings.Contains(html, `id="`+id+`"`) {
			t.Errorf("the page has no #%s", id)
		}
	}
	if !strings.Contains(script, `"/cloud/commands/"`) || !strings.Contains(script, `asleep: ["sleep", t.status.asleep]`) {
		t.Error("app.js sends no command or does not show a camera asleep")
	}
	twice := func(pattern, what string) {
		t.Helper()
		if count := len(regexp.MustCompile(pattern).FindAllString(script, -1)); count != 2 {
			t.Errorf("%s found %d times, want French and English", what, count)
		}
	}
	for _, key := range []string{"asleepText", "wake", "commandGone", "firmwareInstalling", "wifiHelp", "wifiPassword",
		"wifiJoin", "wifiSearching", "wifiNone", "wifiSecured", "wifiOpen", "wifiShort", "wifiTitle", "wifiWarn",
		"commandNames", "commandConfirm"} {
		twice(`(?m)(^\s+|, )`+key+`: `, "text "+key)
	}
	twice(`status: \{[^}]*\basleep: "`, "state asleep")
	twice(`groups: \{[^}]*\bdevice: "`, "group device")
	// Each command the bridge may offer has its button, and each one with a
	// direct effect its confirmation.
	for command := range cloud.Commands {
		twice(`\b`+string(command)+`: "`, "name of "+string(command))
		if command != cloud.CommandScanWiFi && command != cloud.CommandChangeWiFi {
			twice(`\b`+string(command)+`: \[`, "confirmation of "+string(command))
		}
	}
}
