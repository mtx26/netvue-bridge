package manager

import (
	"bufio"
	"bytes"
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// The web interface (#23): one administrator, whose password is stored hashed
// next to the saved cameras, and sessions in memory (a restart logs out).
const (
	sessionCookie     = "netvue_session"
	maxSessions       = 16
	passwordMinLength = 8
	// OWASP's figure for PBKDF2-HMAC-SHA256.
	passwordIterations = 600_000
)

// The page, its style and its script: separate files, so that the CSP needs
// no 'unsafe-inline'.
//
//go:embed web/index.html web/app.css web/app.js
var webFiles embed.FS

type adminPassword struct {
	Salt       string `json:"salt"`
	Hash       string `json:"hash"`
	Iterations int    `json:"iterations"`
}

type webAuth struct {
	file     string // admin.json; empty without persistence: no web interface
	apiToken string
	mu       sync.Mutex
	admin    *adminPassword
	sessions map[string]time.Time // token → expiry
	// sessionLifetime is how long a login lasts (NETVUE_WEB_SESSION_TTL).
	sessionLifetime time.Duration
	// One password check at a time (others get 429): with PBKDF2's cost, a
	// few guesses a second.
	checking sync.Mutex
}

func newWebAuth(file, apiToken string) (*webAuth, error) {
	auth := &webAuth{
		file: file, apiToken: apiToken, sessions: map[string]time.Time{}, sessionLifetime: defaultSettings.webSession,
	}
	if file == "" {
		return auth, nil
	}
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return auth, nil
	}
	var admin adminPassword
	if err == nil {
		err = json.Unmarshal(data, &admin)
	}
	if err == nil && (admin.Salt == "" || admin.Hash == "" || admin.Iterations < 1) {
		err = errors.New("incomplete")
	}
	if err != nil {
		return nil, fmt.Errorf("unreadable web administrator file %s: %w", file, err)
	}
	auth.admin = &admin
	return auth, nil
}

// Handler serves the interface's page and its /ui routes, and lets the API
// through with the bearer token or a web session; without a token, the API
// (on the loopback only) is open, but for the live view and the stills. Browsers' requests
// that change something must come from the interface's own page (CSRF).
func (auth *webAuth) Handler(api http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/api/", auth.guardAPI(api))
	handler := http.NewCrossOriginProtection().Handler(mux)
	if auth.apiToken == "" {
		handler = loopbackHost(handler)
	}
	if auth.file == "" {
		return handler
	}
	for path, file := range map[string]struct{ name, kind string }{
		"/{$}":        {"index.html", "text/html"},
		"/ui/app.css": {"app.css", "text/css"},
		"/ui/app.js":  {"app.js", "text/javascript"},
	} {
		content, _ := webFiles.ReadFile("web/" + file.name)
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", file.kind+"; charset=utf-8")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' blob:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(content)
		})
	}
	mux.HandleFunc("GET /ui/session", auth.handleSession)
	mux.HandleFunc("POST /ui/setup", auth.handleSetup)
	mux.HandleFunc("POST /ui/login", auth.handleLogin)
	mux.HandleFunc("POST /ui/logout", auth.handleLogout)
	mux.HandleFunc("POST /ui/password", auth.handlePassword)
	return handler
}

// loopbackHost refuses, without a token, a Host other than the loopback's: a
// site whose name an attacker points at 127.0.0.1 (DNS rebinding) would
// otherwise reach the open API from the browser of the bridge's machine.
func loopbackHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
		if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			writeAPIError(w, http.StatusMisdirectedRequest, "without an API token, use the bridge at 127.0.0.1")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (auth *webAuth) guardAPI(api http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth.validSession(r) {
			api.ServeHTTP(w, r)
			return
		}
		// Home Assistant never asks for the live view or a still: without a
		// token they still need a session, so that a page of another site
		// cannot start FFmpeg. Another page of the same site (another port of
		// this host) gets the SameSite cookie: it can start one, never read
		// the video.
		open := auth.apiToken == "" && !strings.HasSuffix(r.URL.Path, "/live.mp4") &&
			!strings.HasSuffix(r.URL.Path, "/still.jpg")
		if open || auth.apiToken != "" && subtle.ConstantTimeCompare(
			[]byte(r.Header.Get("Authorization")), []byte("Bearer "+auth.apiToken)) == 1 {
			api.ServeHTTP(w, r)
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="netvue-bridge"`)
		writeAPIError(w, http.StatusUnauthorized, "missing or invalid API token")
	})
}

type sessionResponse struct {
	// Setup: no administrator yet; TokenRequired: the setup asks for the API token.
	Setup         bool `json:"setup"`
	TokenRequired bool `json:"token_required"`
	Authenticated bool `json:"authenticated"`
	// RTSPPassword, for the administrator, of the readers off the loopback (user RTSPUser).
	RTSPPassword string `json:"rtsp_password,omitempty"`
}

func (auth *webAuth) handleSession(w http.ResponseWriter, r *http.Request) {
	auth.mu.Lock()
	setup := auth.admin == nil
	auth.mu.Unlock()
	response := sessionResponse{Setup: setup, TokenRequired: setup && auth.apiToken != "",
		Authenticated: auth.validSession(r)}
	if response.Authenticated && auth.apiToken != "" {
		response.RTSPPassword = RTSPPassword(auth.apiToken)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, response)
}

type passwordRequest struct {
	Password string `json:"password"`
	// APIToken proves, at setup, access to the bridge's token file.
	APIToken string `json:"api_token,omitempty"`
	// NewPassword, to change it.
	NewPassword string `json:"new_password,omitempty"`
}

func (auth *webAuth) handleSetup(w http.ResponseWriter, r *http.Request) {
	var request passwordRequest
	if !decodeJSONRequest(w, r, &request, "invalid setup request") {
		return
	}
	// Without a token the bridge listens on the loopback only: its clients are trusted.
	if auth.apiToken != "" && subtle.ConstantTimeCompare([]byte(request.APIToken), []byte(auth.apiToken)) != 1 {
		slog.Warn("Web setup refused: wrong API token", clientAttrs(r)...)
		writeAPIError(w, http.StatusUnauthorized, "invalid API token")
		return
	}
	auth.mu.Lock()
	exists := auth.admin != nil
	auth.mu.Unlock()
	if exists {
		writeAPIError(w, http.StatusConflict, "administrator already set up")
		return
	}
	admin, err := hashPassword(request.Password)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	auth.mu.Lock()
	defer auth.mu.Unlock()
	if auth.admin != nil {
		writeAPIError(w, http.StatusConflict, "administrator already set up")
		return
	}
	if err := auth.saveLocked(admin); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "unable to save the administrator")
		return
	}
	slog.Info("Web administrator created", clientAttrs(r)...)
	auth.startSessionLocked(w, r)
	w.WriteHeader(http.StatusNoContent)
}

func (auth *webAuth) handleLogin(w http.ResponseWriter, r *http.Request) {
	var request passwordRequest
	if !decodeJSONRequest(w, r, &request, "invalid login request") {
		return
	}
	if !auth.checkPassword(w, r, request.Password, "login") {
		return
	}
	slog.Info("Web login", clientAttrs(r)...)
	auth.mu.Lock()
	auth.startSessionLocked(w, r)
	auth.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (auth *webAuth) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		auth.mu.Lock()
		delete(auth.sessions, cookie.Value)
		auth.mu.Unlock()
	}
	http.SetCookie(w, auth.cookie(r, "", -1))
	w.WriteHeader(http.StatusNoContent)
}

// handlePassword changes the password and closes every other session.
func (auth *webAuth) handlePassword(w http.ResponseWriter, r *http.Request) {
	var request passwordRequest
	if !decodeJSONRequest(w, r, &request, "invalid password request") {
		return
	}
	if !auth.validSession(r) {
		writeAPIError(w, http.StatusUnauthorized, "not logged in")
		return
	}
	if !auth.checkPassword(w, r, request.Password, "password change") {
		return
	}
	admin, err := hashPassword(request.NewPassword)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	auth.mu.Lock()
	defer auth.mu.Unlock()
	if err := auth.saveLocked(admin); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "unable to save the administrator")
		return
	}
	clear(auth.sessions)
	auth.startSessionLocked(w, r)
	w.WriteHeader(http.StatusNoContent)
}

func (auth *webAuth) validSession(r *http.Request) bool {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	auth.mu.Lock()
	defer auth.mu.Unlock()
	expiry, found := auth.sessions[cookie.Value]
	if found && time.Now().After(expiry) {
		delete(auth.sessions, cookie.Value)
		return false
	}
	return found
}

func (auth *webAuth) startSessionLocked(w http.ResponseWriter, r *http.Request) {
	if len(auth.sessions) >= maxSessions {
		// The oldest session goes.
		var oldest string
		for token, expiry := range auth.sessions {
			if oldest == "" || expiry.Before(auth.sessions[oldest]) {
				oldest = token
			}
		}
		delete(auth.sessions, oldest)
	}
	token := randomHex(32)
	auth.sessions[token] = time.Now().Add(auth.sessionLifetime)
	http.SetCookie(w, auth.cookie(r, token, int(auth.sessionLifetime/time.Second)))
}

func (auth *webAuth) cookie(r *http.Request, value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name: sessionCookie, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		// Behind a TLS reverse proxy (docs/bridge.md).
		Secure: r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
	}
}

// checkPassword answers 401 or 429 itself, and logs the refusal of what it guards.
func (auth *webAuth) checkPassword(w http.ResponseWriter, r *http.Request, password, what string) bool {
	if !auth.checking.TryLock() {
		slog.Warn("Web "+what+" refused: another password check in progress", clientAttrs(r)...)
		writeAPIError(w, http.StatusTooManyRequests, "another password check is in progress")
		return false
	}
	defer auth.checking.Unlock()
	auth.mu.Lock()
	admin := auth.admin
	auth.mu.Unlock()
	if admin != nil {
		salt, err := hex.DecodeString(admin.Salt)
		if err == nil {
			key, err := pbkdf2.Key(sha256.New, password, salt, admin.Iterations, sha256.Size)
			if err == nil && subtle.ConstantTimeCompare([]byte(hex.EncodeToString(key)), []byte(admin.Hash)) == 1 {
				return true
			}
		}
	}
	slog.Warn("Web "+what+" refused: wrong password", clientAttrs(r)...)
	writeAPIError(w, http.StatusUnauthorized, "invalid password")
	return false
}

// clientAttrs names the client in a log line; X-Forwarded-For, set by any
// client, is only reported next to it.
func clientAttrs(r *http.Request) []any {
	client, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		client = r.RemoteAddr
	}
	attrs := []any{"client", client}
	if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
		attrs = append(attrs, "forwarded_for", forwarded)
	}
	return attrs
}

func (auth *webAuth) saveLocked(admin *adminPassword) error {
	data, err := json.Marshal(admin)
	if err != nil {
		return err
	}
	if err := writeFileSynced(auth.file, data); err != nil {
		return err
	}
	auth.admin = admin
	return nil
}

func hashPassword(password string) (*adminPassword, error) {
	if len([]rune(password)) < passwordMinLength {
		return nil, errors.New("password must have at least 8 characters")
	}
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	key, err := pbkdf2.Key(sha256.New, password, salt, passwordIterations, sha256.Size)
	if err != nil {
		return nil, err
	}
	return &adminPassword{Salt: hex.EncodeToString(salt), Hash: hex.EncodeToString(key),
		Iterations: passwordIterations}, nil
}

func randomHex(size int) string {
	value := make([]byte, size)
	_, _ = rand.Read(value)
	return hex.EncodeToString(value)
}

// handleLive streams a camera's RTSP stream (?quality=sd: its sub-stream) as
// fragmented MP4, which a browser's <video> plays. FFmpeg copies the H.264 and
// AAC it reads on the loopback (no credentials there), without transcoding;
// it stops when the browser closes the view.
func (manager *Manager) handleLive(w http.ResponseWriter, r *http.Request) {
	camera, found := manager.Camera(r.PathValue("host"))
	if !found {
		writeAPIError(w, http.StatusNotFound, ErrCameraNotFound.Error())
		return
	}
	source := camera.RTSPURL
	if r.URL.Query().Get("quality") == qualitySD && camera.SubStream != nil {
		source += subStreamSuffix
	}
	select {
	case manager.liveViewers <- struct{}{}:
		defer func() { <-manager.liveViewers }()
	default:
		writeAPIError(w, http.StatusServiceUnavailable, "too many live views")
		return
	}
	ffmpeg, err := manager.ffmpeg()
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, "FFmpeg unavailable")
		return
	}
	// Arrival times: FFmpeg reads the sub-stream's DTS as 0 and, without them,
	// never ends its analysis (seen with the simulator).
	cmd := exec.CommandContext(r.Context(), ffmpeg, "-hide_banner", "-loglevel", "error",
		"-use_wallclock_as_timestamps", "1", "-rtsp_transport", "tcp",
		// Ends a published stream that sends nothing (µs).
		"-timeout", "10000000", "-i", source, "-c", "copy",
		"-f", "mp4", "-movflags", "frag_keyframe+empty_moov+default_base_moof", "pipe:1")
	var stderr stderrTail
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, "unable to start FFmpeg")
		return
	}
	output := bufio.NewReaderSize(stdout, 64<<10)
	if _, err := output.Peek(1); err != nil {
		_ = cmd.Wait() // FFmpeg ended: its whole error is in stderr
		writeAPIError(w, http.StatusBadGateway, stderr.annotate(errors.New("live stream unavailable")).Error())
		return
	}
	// The request's end kills FFmpeg; so does the handler's, if the browser
	// stops reading first.
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	controller := http.NewResponseController(w)
	buffer := make([]byte, 32<<10)
	for {
		n, err := output.Read(buffer)
		if n > 0 {
			// A browser that stops reading (suspended tab) frees its place.
			_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, writeErr := w.Write(buffer[:n]); writeErr != nil || controller.Flush() != nil {
				return
			}
		}
		if err != nil || r.Context().Err() != nil {
			return
		}
	}
}

// handleStill answers one JPEG image of a camera, for the web page's tiles:
// from its sub-stream when it runs, lighter to decode.
func (manager *Manager) handleStill(w http.ResponseWriter, r *http.Request) {
	camera, found := manager.Camera(r.PathValue("host"))
	if !found {
		writeAPIError(w, http.StatusNotFound, ErrCameraNotFound.Error())
		return
	}
	source := camera.RTSPURL
	if camera.SubStream != nil && camera.SubStream.State == "connected" {
		source += subStreamSuffix
	}
	// Covers the wait for a keyframe, as a stream starts with none.
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	// One still at a time: the page asks for all its tiles at once.
	select {
	case manager.stills <- struct{}{}:
		defer func() { <-manager.stills }()
	case <-ctx.Done():
		writeAPIError(w, http.StatusServiceUnavailable, "too many stills")
		return
	}
	ffmpeg, err := manager.ffmpeg()
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, "FFmpeg unavailable")
		return
	}
	// Keyframes only are decoded, by one thread: the first one is the still.
	// Arrival times: see handleLive.
	cmd := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-loglevel", "error",
		"-use_wallclock_as_timestamps", "1", "-rtsp_transport", "tcp", "-timeout", "10000000",
		"-skip_frame", "nokey", "-threads", "1", "-i", source, "-an", "-frames:v", "1",
		"-vf", "scale='min(960,iw)':-2", "-q:v", "4", "-f", "mjpeg", "pipe:1")
	var image bytes.Buffer
	var stderr stderrTail
	cmd.Stdout, cmd.Stderr = &image, &stderr
	if err := cmd.Run(); err != nil || image.Len() == 0 {
		writeAPIError(w, http.StatusBadGateway, stderr.annotate(errors.New("still unavailable")).Error())
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(image.Bytes())
}
