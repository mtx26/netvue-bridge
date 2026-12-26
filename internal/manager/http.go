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
const revision = 39

type statusResponse struct {
	Version  string `json:"version"`
	Revision int    `json:"revision"`
	// InstanceID changes only with the bridge's data (loadInstanceID).
	InstanceID string `json:"instance_id"`
	// RTSPPort is where the streams are read (--rtsp-listen).
	RTSPPort int      `json:"rtsp_port"`
	Cameras  []Camera `json:"cameras"`
	// Accounts are the Netvue accounts, in the order added.
	Accounts []AccountStatus `json:"accounts"`
}

type addCameraRequest struct {
	Host       string `json:"host"`
	StreamName string `json:"stream_name"`
	Quality    string `json:"quality"`
	// RelayQuality is only a new camera's.
	RelayQuality string `json:"relay_quality"`
	// Name, when absent, leaves an existing camera's unchanged.
	Name *string `json:"name"`
}

// updateCameraRequest changes what it gives; the stream name never changes:
// Frigate and the other players read the camera by it.
type updateCameraRequest struct {
	Host         *string `json:"host"`
	Quality      *string `json:"quality"`
	RelayQuality *string `json:"relay_quality"`
	Name         *string `json:"name"`
}

func (manager *Manager) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/status", manager.handleStatus)
	mux.HandleFunc("POST /api/v1/discovery", manager.handleDiscovery)
	mux.HandleFunc("POST /api/v1/wifi-qr", handleWiFiQR)
	mux.HandleFunc("POST /api/v1/setup/label", manager.handleSetupLabel)
	mux.HandleFunc("POST /api/v1/setup/search", manager.handleSetupSearch)
	mux.HandleFunc("POST /api/v1/setup/bind", manager.handleSetupBind)
	mux.HandleFunc("POST /api/v1/cameras", manager.handleAddCamera)
	mux.HandleFunc("GET /api/v1/cameras/{host}", manager.handleGetCamera)
	mux.HandleFunc("POST /api/v1/cameras/{host}/start", manager.handleStartCamera)
	mux.HandleFunc("POST /api/v1/cameras/{host}/stop", manager.handleStopCamera)
	mux.HandleFunc("PATCH /api/v1/cameras/{host}", manager.handleUpdateCamera)
	mux.HandleFunc("DELETE /api/v1/cameras/{host}", manager.handleDeleteCamera)
	mux.HandleFunc("GET /api/v1/cameras/{host}/live.mp4", manager.handleLive)
	mux.HandleFunc("GET /api/v1/cameras/{host}/still.jpg", manager.handleStill)
	mux.HandleFunc("PUT /api/v1/cloud/accounts", manager.handlePutCloudAccount)
	mux.HandleFunc("DELETE /api/v1/cloud/accounts/{email}", manager.handleDeleteCloudAccount)
	mux.HandleFunc("POST /api/v1/cloud/signup", manager.handleSignUp)
	mux.HandleFunc("POST /api/v1/cloud/password-reset", manager.handlePasswordReset)
	mux.HandleFunc("PUT /api/v1/cameras/{host}/cloud/settings/{key}", manager.handlePutCloudSetting)
	mux.HandleFunc("GET /api/v1/cameras/{host}/cloud/shares", manager.handleGetShares)
	mux.HandleFunc("POST /api/v1/cameras/{host}/cloud/shares", manager.handleAddShare)
	mux.HandleFunc("PUT /api/v1/cameras/{host}/cloud/shares/{id}", manager.handleSetShare)
	mux.HandleFunc("DELETE /api/v1/cameras/{host}/cloud/shares/{id}", manager.handleStopShare)
	mux.HandleFunc("POST /api/v1/cameras/{host}/cloud/leave", manager.handleLeaveShare)
	mux.HandleFunc("POST /api/v1/cameras/{host}/cloud/commands/{command}", manager.handleCloudCommand)
	return mux
}

// startDiscovery takes the discovery lock for one search, which ends with the
// request or the manager; done releases it. A search already running is
// waited for, for wait at most. A nil context means the error is written.
func (manager *Manager) startDiscovery(w http.ResponseWriter, r *http.Request, wait time.Duration) (context.Context, func()) {
	deadline := time.Now().Add(wait)
	for !manager.discoveryMu.TryLock() {
		if !time.Now().Before(deadline) {
			writeAPIError(w, http.StatusConflict, "discovery already in progress")
			return nil, nil
		}
		select {
		case <-r.Context().Done():
			return nil, nil
		case <-manager.ctx.Done():
			writeManagerError(w, ErrManagerClosed)
			return nil, nil
		case <-time.After(100 * time.Millisecond):
		}
	}
	manager.mu.RLock()
	closed := manager.closed || manager.ctx.Err() != nil
	manager.mu.RUnlock()
	if closed {
		manager.discoveryMu.Unlock()
		writeManagerError(w, ErrManagerClosed)
		return nil, nil
	}
	ctx, cancel := context.WithCancel(r.Context())
	stop := context.AfterFunc(manager.ctx, cancel)
	return ctx, func() {
		stop()
		cancel()
		manager.discoveryMu.Unlock()
	}
}

func (manager *Manager) handleDiscovery(w http.ResponseWriter, r *http.Request) {
	ctx, done := manager.startDiscovery(w, r, 0)
	if ctx == nil {
		return
	}
	defer done()
	discovered, err := manager.discoverLAN(ctx, manager.source, manager.settings.discoveryDuration)
	if err != nil {
		writeManagerError(w, err)
		return
	}
	cameras, err := manager.cacheDiscoveryResults(discovered)
	if err != nil {
		writeManagerError(w, err)
		return
	}
	found := map[string]bool{}
	for _, camera := range cameras {
		if camera.Metadata != nil {
			found[strings.ToUpper(camera.Metadata.SerialNumber)] = true
		}
	}
	// Apart from the LAN's cameras, and only when asked: a search that follows
	// a camera on the LAN does not wait for the cloud.
	reply := map[string]any{"cameras": cameras}
	if r.URL.Query().Get("relay") == "1" {
		reply["relay"] = manager.relayCandidates(ctx, found)
	}
	writeJSON(w, http.StatusOK, reply)
}

func (manager *Manager) handleStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, statusResponse{Version: Version, Revision: revision, InstanceID: manager.instanceID,
		RTSPPort: manager.rtspPort, Cameras: manager.Cameras(), Accounts: manager.accountStatuses()})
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
	rtspListenRetry        = 30 * time.Second
	listenRTSP             = netvue.ListenRTSP
	requireRTSPCredentials = (*netvue.RTSPServer).RequireCredentials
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

// Run serves the control API on listenAddress (127.0.0.1:8765 by default) and
// the camera streams in RTSP on rtspAddress (127.0.0.1:8554 by default).
func Run(ctx context.Context, source, listenAddress, rtspAddress string) error {
	token, err := APIToken()
	if err != nil {
		return err
	}
	if err := validateListenAddress(listenAddress, token != ""); err != nil {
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
		requireRTSPCredentials(rtsp, RTSPUser, RTSPPassword(apiToken))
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
		auth.sessionLifetime = manager.settings.webSession
	}
	if err == nil {
		err = manager.restoreCameras()
	}
	if err == nil {
		manager.startCloud()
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
	// Withdrawn before run returns: Home Assistant drops the bridge's offer.
	announceCtx, stopAnnounce := context.WithCancel(ctx)
	announced := make(chan struct{})
	go func() {
		defer close(announced)
		if service, wanted := mdnsService(source, listenAddress, manager.instanceID); wanted && manager.settings.mdns {
			announceMDNS(announceCtx, service)
		}
	}()
	defer func() {
		stopAnnounce()
		<-announced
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

// validateRTSPAddress accepts 127.0.0.1 or all interfaces, on a fixed port:
// Frigate and Home Assistant on the bridge's host read rtsp://127.0.0.1:<port>,
// the port the status gives. Off the loopback only with a token.
func validateRTSPAddress(address string, authenticated bool) error {
	host, portText, err := net.SplitHostPort(address)
	ip := net.ParseIP(host)
	port, portErr := strconv.Atoi(portText)
	if err != nil || ip == nil || portErr != nil || port < 1 || port > 65535 || !readableOnLoopback(ip) {
		return errors.New("RTSP must listen on 127.0.0.1 or all interfaces, with a valid port")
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
