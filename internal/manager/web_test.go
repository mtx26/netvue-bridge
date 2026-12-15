package manager

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
	if page := client.do("GET", "/", "", false); page.Code != http.StatusOK ||
		!strings.Contains(page.Header().Get("Content-Security-Policy"), "img-src blob:") {
		// The Wi-Fi QR code is shown from a blob URL.
		t.Fatalf("page: status %d, policy %q", page.Code, page.Header().Get("Content-Security-Policy"))
	}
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
	for range maxLiveViewers {
		manager.liveViewers <- struct{}{}
	}
	result = httptest.NewRecorder()
	manager.Handler().ServeHTTP(result, httptest.NewRequest("GET", "/api/v1/cameras/192.168.10.3/live.mp4", nil))
	if result.Code != http.StatusServiceUnavailable {
		t.Fatalf("live views beyond the limit: %d", result.Code)
	}
}

func TestWebAccountWithoutATokenGuardsTheLiveViewOnly(t *testing.T) {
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
	client.want("POST", "/ui/login", `{"password":"long enough"}`, false, http.StatusNoContent)
	client.want("GET", "/api/v1/cameras/192.168.10.3/live.mp4", "", false, http.StatusOK)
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
