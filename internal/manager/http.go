package manager

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mtx26/netvue-bridge/internal/netvue"
)

// Version identifies the build; the image sets it with
// -ldflags "-X github.com/mtx26/netvue-bridge/internal/manager.Version=<X.Y.Z or commit>".
var Version = "dev"

// revision rises with every change to the bridge's code (checked by CI): Home
// Assistant flags a bridge older than the revision it was written with.
const revision = 3

type statusResponse struct {
	Version  string `json:"version"`
	Revision int    `json:"revision"`
	// InstanceID changes only with the bridge's data (loadInstanceID).
	InstanceID string `json:"instance_id"`
	// FrigateLink tells whether NETVUE_FRIGATE_URL is set.
	FrigateLink bool     `json:"frigate_link"`
	Cameras     []Camera `json:"cameras"`
}

type addCameraRequest struct {
	Host       string `json:"host"`
	StreamName string `json:"stream_name"`
	Quality    string `json:"quality"`
	// Name and Frigate ("", "link" or "adopt"), when absent, leave an existing
	// camera's unchanged.
	Name    *string `json:"name"`
	Frigate *string `json:"frigate"`
	// frigateWritten and frigateKey, restored from the saved cameras.
	frigateWritten, frigateKey string
}

// updateCameraRequest changes what it gives; the stream name never changes:
// Frigate and the other players read the camera by it.
type updateCameraRequest struct {
	Host    *string `json:"host"`
	Quality *string `json:"quality"`
	Name    *string `json:"name"`
	Frigate *string `json:"frigate"`
}

func (manager *Manager) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/status", manager.handleStatus)
	mux.HandleFunc("GET /api/v1/webrtc/config", manager.handleGetWebRTCConfig)
	mux.HandleFunc("PUT /api/v1/webrtc/config", manager.handlePutWebRTCConfig)
	mux.HandleFunc("POST /api/v1/discovery", manager.handleDiscovery)
	mux.HandleFunc("POST /api/v1/cameras", manager.handleAddCamera)
	mux.HandleFunc("GET /api/v1/cameras/{host}", manager.handleGetCamera)
	mux.HandleFunc("POST /api/v1/cameras/{host}/start", manager.handleStartCamera)
	mux.HandleFunc("POST /api/v1/cameras/{host}/stop", manager.handleStopCamera)
	mux.HandleFunc("PATCH /api/v1/cameras/{host}", manager.handleUpdateCamera)
	mux.HandleFunc("DELETE /api/v1/cameras/{host}", manager.handleDeleteCamera)
	mux.HandleFunc("GET /api/v1/cameras/{host}/live.mp4", manager.handleLive)
	mux.HandleFunc("GET /api/v1/webrtc/ice", manager.handleWebRTCICE)
	return mux
}

func (manager *Manager) handleDiscovery(w http.ResponseWriter, r *http.Request) {
	if !manager.discoveryMu.TryLock() {
		writeAPIError(w, http.StatusConflict, "discovery already in progress")
		return
	}
	defer manager.discoveryMu.Unlock()
	manager.mu.RLock()
	closed := manager.closed || manager.ctx.Err() != nil
	manager.mu.RUnlock()
	if closed {
		writeManagerError(w, ErrManagerClosed)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(manager.ctx, cancel)
	defer stop()
	discovered, err := manager.discoverLAN(ctx, manager.source)
	if err != nil {
		writeManagerError(w, err)
		return
	}
	cameras, err := manager.cacheDiscoveryResults(discovered)
	if err != nil {
		writeManagerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]netvue.DiscoveryResult{"cameras": cameras})
}

func (manager *Manager) handleStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, statusResponse{Version: Version, Revision: revision, InstanceID: manager.instanceID,
		FrigateLink: manager.frigate != nil, Cameras: manager.Cameras()})
}

// decodeJSONRequest decodes a body of exactly one JSON object into request;
// invalid is the error message of a body that does not decode.
func decodeJSONRequest(w http.ResponseWriter, r *http.Request, request any, invalid string) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(request); err != nil {
		writeAPIError(w, http.StatusBadRequest, invalid)
		return false
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		writeAPIError(w, http.StatusBadRequest, "request must contain one JSON object")
		return false
	}
	return true
}

type webRTCConfigResponse struct {
	Enabled         bool   `json:"enabled"`
	KeyID           string `json:"key_id"`
	TokenConfigured bool   `json:"token_configured"`
}

func turnResponse(settings turnSettings) webRTCConfigResponse {
	return webRTCConfigResponse{
		Enabled: settings.Enabled, KeyID: settings.KeyID, TokenConfigured: settings.Token != "",
	}
}

func (manager *Manager) handleGetWebRTCConfig(w http.ResponseWriter, _ *http.Request) {
	turn := manager.turn
	turn.mu.Lock()
	settings := turnSettings{Enabled: !turn.disabled, KeyID: turn.keyID, Token: turn.token}
	turn.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, turnResponse(settings))
}

func (manager *Manager) handlePutWebRTCConfig(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Enabled *bool   `json:"enabled"`
		KeyID   *string `json:"key_id"`
		Token   *string `json:"api_token"`
	}
	if !decodeJSONRequest(w, r, &request, "invalid settings request") {
		return
	}
	if request.Enabled == nil && request.KeyID == nil && request.Token == nil {
		writeAPIError(w, http.StatusBadRequest, "no settings provided")
		return
	}
	// Applied in memory: the environment configuration returns on restart.
	turn := manager.turn
	turn.mu.Lock()
	current := turnSettings{Enabled: !turn.disabled, KeyID: turn.keyID, Token: turn.token}
	if request.Enabled != nil {
		current.Enabled = *request.Enabled
	}
	if request.KeyID != nil {
		current.KeyID = *request.KeyID
	}
	if request.Token != nil {
		current.Token = *request.Token
	}
	if !validTURNSettings(current) {
		turn.mu.Unlock()
		writeAPIError(w, http.StatusBadRequest, "invalid TURN settings")
		return
	}
	// HA re-sends unchanged settings at each start: keep the cached credentials then.
	if current != (turnSettings{Enabled: !turn.disabled, KeyID: turn.keyID, Token: turn.token}) {
		turn.disabled, turn.keyID, turn.token = !current.Enabled, current.KeyID, current.Token
		turn.servers, turn.expires, turn.retry = nil, time.Time{}, time.Time{}
	}
	turn.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, turnResponse(current))
}

func (manager *Manager) handleAddCamera(w http.ResponseWriter, r *http.Request) {
	var request addCameraRequest
	if !decodeJSONRequest(w, r, &request, "invalid camera request") || r.Context().Err() != nil {
		return
	}
	camera, added, err := manager.addAndSaveCamera(request)
	if err != nil {
		writeManagerError(w, err)
		return
	}
	status := http.StatusOK
	if added {
		status = http.StatusAccepted
	}
	writeJSON(w, status, camera)
}

func (manager *Manager) handleGetCamera(w http.ResponseWriter, r *http.Request) {
	host := r.PathValue("host")
	if _, err := normalizeCameraHost(host); err != nil {
		writeManagerError(w, err)
		return
	}
	camera, found := manager.Camera(host)
	if !found {
		writeAPIError(w, http.StatusNotFound, ErrCameraNotFound.Error())
		return
	}
	writeJSON(w, http.StatusOK, camera)
}

func (manager *Manager) handleStartCamera(w http.ResponseWriter, r *http.Request) {
	camera, started, err := manager.StartCamera(r.Context(), r.PathValue("host"))
	if err != nil {
		writeManagerError(w, err)
		return
	}
	status := http.StatusOK
	if started {
		status = http.StatusAccepted
	}
	writeJSON(w, status, camera)
}

func (manager *Manager) handleUpdateCamera(w http.ResponseWriter, r *http.Request) {
	var request updateCameraRequest
	if !decodeJSONRequest(w, r, &request, "invalid camera request") {
		return
	}
	camera, err := manager.UpdateCamera(r.Context(), r.PathValue("host"), request)
	if err != nil {
		writeManagerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, camera)
}

func (manager *Manager) handleStopCamera(w http.ResponseWriter, r *http.Request) {
	camera, err := manager.StopCamera(r.Context(), r.PathValue("host"))
	if err != nil {
		writeManagerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, camera)
}

func (manager *Manager) handleDeleteCamera(w http.ResponseWriter, r *http.Request) {
	deleted, err := manager.DeleteCamera(r.Context(), r.PathValue("host"))
	if err != nil {
		writeManagerError(w, err)
		return
	}
	if !deleted {
		writeAPIError(w, http.StatusNotFound, ErrCameraNotFound.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func writeManagerError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidCamera):
		writeAPIError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrCameraNotFound):
		writeAPIError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrCameraConflict):
		writeAPIError(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrManagerClosed),
		errors.Is(err, context.Canceled),
		errors.Is(err, context.DeadlineExceeded):
		writeAPIError(w, http.StatusServiceUnavailable, err.Error())
	default:
		writeAPIError(w, http.StatusInternalServerError, err.Error())
	}
}

func writeAPIError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		return
	}
}

// Variables so that tests can shorten the retry or observe the RTSP server.
var (
	rtspListenRetry = 30 * time.Second
	listenRTSP      = netvue.ListenRTSP
)

// apiTokenFileEnv names the file (a Docker secret) holding the bearer token of
// the control API; without it the API stays on the loopback.
const apiTokenFileEnv = "NETVUE_API_TOKEN_FILE"

// APIToken is the control API token read from NETVUE_API_TOKEN_FILE, "" when
// the variable is unset.
func APIToken() (string, error) {
	path := os.Getenv(apiTokenFileEnv)
	if path == "" {
		return "", nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", apiTokenFileEnv, err)
	}
	token := strings.TrimSpace(string(data))
	if len(token) < 16 {
		return "", fmt.Errorf("%s must hold a token of at least 16 characters", apiTokenFileEnv)
	}
	return token, nil
}

// RTSPUser is the user that RTSP readers off the loopback give, with
// RTSPPassword, when the API has a token.
const RTSPUser = "netvue"

// RTSPPassword is derived from the API token, so that Home Assistant, which
// has the token, can read the streams without a second secret, and a reader
// given this password cannot administer the bridge. It also opens the
// backchannel: the holder can talk through the camera.
func RTSPPassword(apiToken string) string {
	mac := hmac.New(sha256.New, []byte(apiToken))
	mac.Write([]byte("netvue-bridge rtsp"))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

// Run serves the control API on listenAddress and the camera streams in RTSP
// on rtspAddress (127.0.0.1:8554 by default).
func Run(ctx context.Context, source, listenAddress, rtspAddress string) error {
	token, err := APIToken()
	if err != nil {
		return err
	}
	if err := validateRTSPAddress(rtspAddress, token != ""); err != nil {
		return err
	}
	return run(ctx, source, listenAddress, rtspAddress, token)
}

func run(ctx context.Context, source, listenAddress, rtspAddress, apiToken string) error {
	if ctx == nil {
		return errors.New("service context is required")
	}
	if err := validateListenAddress(listenAddress, apiToken != ""); err != nil {
		return err
	}
	// During a stack update the previous bridge may still hold the port.
	rtsp, err := listenRTSP(rtspAddress)
	for deadline := time.Now().Add(rtspListenRetry); err != nil && time.Now().Before(deadline); {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Second):
		}
		rtsp, err = listenRTSP(rtspAddress)
	}
	if err != nil {
		return err
	}
	// Closed after the manager: camera sessions stop publishing first.
	defer rtsp.Close()
	if apiToken != "" {
		rtsp.RequireCredentials(RTSPUser, RTSPPassword(apiToken))
	}
	manager, err := New(ctx, source, rtsp)
	if err != nil {
		return err
	}
	// The web interface keeps its administrator, and the bridge its identity,
	// next to the saved cameras.
	adminFile := ""
	if manager.camerasFile != "" {
		directory := filepath.Dir(manager.camerasFile)
		adminFile = filepath.Join(directory, "admin.json")
		manager.instanceID, err = loadInstanceID(filepath.Join(directory, "bridge_id"))
	} else {
		slog.Warn(camerasFileEnv + " is not set: the cameras are forgotten at each restart")
	}
	var auth *webAuth
	if err == nil {
		auth, err = newWebAuth(adminFile, apiToken)
	}
	if err == nil {
		err = manager.restoreCameras()
	}
	if err != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return errors.Join(err, manager.Close(closeCtx))
	}
	listener, err := net.Listen("tcp", listenAddress)
	if err != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if closeErr := manager.Close(shutdownCtx); closeErr != nil {
			return errors.Join(fmt.Errorf("listen for control API: %w", err), closeErr)
		}
		return fmt.Errorf("listen for control API: %w", err)
	}
	// With a token, every API request needs it or a web session, loopback
	// included: behind a reverse proxy every client is local.
	server := &http.Server{
		Handler:           auth.Handler(manager.Handler()),
		ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout:       5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	serveResult := make(chan error, 1)
	go func() {
		serveResult <- server.Serve(listener)
	}()
	rtspStopped := make(chan error, 1)
	go func() {
		rtspStopped <- rtsp.Wait()
	}()

	var serveErr error
	select {
	case err := <-serveResult:
		if !errors.Is(err, http.ErrServerClosed) {
			serveErr = fmt.Errorf("serve control API: %w", err)
		}
	case err := <-rtspStopped:
		// The exit makes Swarm restart the bridge.
		serveErr = fmt.Errorf("RTSP server stopped: %w", err)
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	managerErr := manager.Close(shutdownCtx)
	serverErr := server.Shutdown(shutdownCtx)
	if serverErr != nil {
		_ = server.Close()
	}
	if managerErr != nil {
		managerErr = fmt.Errorf("stop camera sessions: %w", managerErr)
	}
	if serverErr != nil {
		serverErr = fmt.Errorf("stop control API: %w", serverErr)
	}
	return errors.Join(serveErr, managerErr, serverErr)
}

// readableOnLoopback is 127.0.0.1 or all interfaces: the readers and the
// healthcheck on the bridge's host call 127.0.0.1.
func readableOnLoopback(ip net.IP) bool {
	return ip.Equal(net.IPv4(127, 0, 0, 1)) || ip.IsUnspecified()
}

// validateRTSPAddress accepts 127.0.0.1 or all interfaces, port 8554: Frigate
// and Home Assistant on the bridge's host read rtsp://127.0.0.1:8554. Off the
// loopback only with a token.
func validateRTSPAddress(address string, authenticated bool) error {
	host, port, err := net.SplitHostPort(address)
	ip := net.ParseIP(host)
	if err != nil || ip == nil || port != "8554" || !readableOnLoopback(ip) {
		return errors.New("RTSP must listen on 127.0.0.1 or all interfaces, port 8554")
	}
	if !ip.IsLoopback() && !authenticated {
		return fmt.Errorf("RTSP off the loopback requires %s", apiTokenFileEnv)
	}
	return nil
}

// validateListenAddress accepts 127.0.0.1 or all interfaces, the latter only
// with a token: the healthcheck calls 127.0.0.1.
func validateListenAddress(address string, authenticated bool) error {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("invalid control API address: %w", err)
	}
	ip := net.ParseIP(host)
	port, portErr := strconv.Atoi(portText)
	if ip == nil || portErr != nil || port < 1 || port > 65535 || !readableOnLoopback(ip) {
		return errors.New("control API must listen on 127.0.0.1 or all interfaces, with a valid port")
	}
	if !ip.IsLoopback() && !authenticated {
		return fmt.Errorf("control API off the loopback requires %s", apiTokenFileEnv)
	}
	return nil
}
