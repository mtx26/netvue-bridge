package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mtx26/netvue-bridge/internal/netvue"
)

func TestRunCommandSanitizesSessionErrors(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)

	runTest := func(context.Context, string, string, string, time.Duration) error {
		return fmt.Errorf("%w: secret payload", netvue.ErrProtocol)
	}
	code := runCommand(context.Background(), []string{
		"test", "--source", "192.0.2.10", "--camera", "192.0.2.20",
		"--rtsp", "rtsp://127.0.0.1:8554/test", "--duration", "1s",
	}, runTest, nil, nil)
	if code != 1 || !strings.Contains(logs.String(), "Invalid Netvue protocol data") ||
		strings.Contains(logs.String(), "secret payload") {
		t.Fatalf("exit = %d, log = %q", code, logs.String())
	}
}

func TestRunCommandLogsTheVersionAtStart(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)

	runManager := func(context.Context, string, string, string) error { return nil }
	code := runCommand(context.Background(), []string{"serve", "--source", "192.0.2.10"}, nil, nil, runManager)
	if code != 0 || !strings.Contains(logs.String(), `msg="Netvue bridge starting" command=serve version=dev`) {
		t.Fatalf("exit = %d, log = %q", code, logs.String())
	}
}

func TestRunCommandUsesBoundedSessionForTest(t *testing.T) {
	called := false
	runTest := func(_ context.Context, source, camera, rtspURL string, duration time.Duration) error {
		called = true
		if source != "192.0.2.10" || camera != "192.0.2.20" ||
			rtspURL != "rtsp://127.0.0.1:8554/test" || duration != 15*time.Second {
			t.Fatalf("test session args = %q %q %q %s", source, camera, rtspURL, duration)
		}
		return nil
	}
	runContinuous := func(context.Context, string, string, string) error {
		t.Fatal("continuous runner called for test command")
		return nil
	}
	runManager := func(context.Context, string, string, string) error {
		t.Fatal("manager runner called for test command")
		return nil
	}

	code := runCommand(context.Background(), []string{
		"test",
		"--source", "192.0.2.10",
		"--camera", "192.0.2.20",
		"--rtsp", "rtsp://127.0.0.1:8554/test",
		"--duration", "15s",
	}, runTest, runContinuous, runManager)
	if code != 0 || !called {
		t.Fatalf("runCommand() = %d, test runner called = %v", code, called)
	}
}

func TestRunCommandUsesContinuousSupervisorForRun(t *testing.T) {
	called := false
	runTest := func(context.Context, string, string, string, time.Duration) error {
		t.Fatal("bounded runner called for run command")
		return nil
	}
	runContinuous := func(_ context.Context, source, camera, rtspURL string) error {
		called = true
		if source != "192.0.2.10" || camera != "192.0.2.20" ||
			rtspURL != "rtsp://127.0.0.1:8554/test" {
			t.Fatalf("continuous session args = %q %q %q", source, camera, rtspURL)
		}
		return nil
	}
	runManager := func(context.Context, string, string, string) error {
		t.Fatal("manager runner called for run command")
		return nil
	}

	code := runCommand(context.Background(), []string{
		"run",
		"--source", "192.0.2.10",
		"--camera", "192.0.2.20",
		"--rtsp", "rtsp://127.0.0.1:8554/test",
	}, runTest, runContinuous, runManager)
	if code != 0 || !called {
		t.Fatalf("runCommand() = %d, continuous runner called = %v", code, called)
	}
}

func TestParseTestDurationRequiresPositiveValueWithoutUpperLimit(t *testing.T) {
	args := []string{
		"--source", "192.0.2.10",
		"--camera", "192.0.2.20",
		"--rtsp", "rtsp://127.0.0.1:8554/test",
	}
	for _, test := range []struct {
		name        string
		duration    string
		want        time.Duration
		wantInvalid bool
	}{
		{name: "missing", wantInvalid: true},
		{name: "zero", duration: "0s", wantInvalid: true},
		{name: "negative", duration: "-1s", wantInvalid: true},
		{name: "malformed", duration: "later", wantInvalid: true},
		{name: "over 24 hours", duration: "25h", want: 25 * time.Hour},
	} {
		t.Run(test.name, func(t *testing.T) {
			testArgs := append([]string(nil), args...)
			if test.duration != "" {
				testArgs = append(testArgs, "--duration", test.duration)
			}
			config, err := parseCommandFlags("test", testArgs)
			if test.wantInvalid {
				if err == nil {
					t.Fatal("parseCommandFlags() accepted an invalid duration")
				}
				return
			}
			if err != nil {
				t.Fatalf("parseCommandFlags() error = %v", err)
			}
			if config.duration != test.want {
				t.Fatalf("parsed duration = %s, want %s", config.duration, test.want)
			}
		})
	}
}

func TestRunCommandRejectsInvalidConfigurationBeforeStarting(t *testing.T) {
	called := false
	runTest := func(context.Context, string, string, string, time.Duration) error {
		called = true
		return nil
	}
	runContinuous := func(context.Context, string, string, string) error {
		called = true
		return nil
	}
	runManager := func(context.Context, string, string, string) error {
		called = true
		return nil
	}

	code := runCommand(context.Background(), []string{"run", "--source", "192.0.2.10"},
		runTest, runContinuous, runManager)
	if code != 2 || called {
		t.Fatalf("runCommand() = %d, runner called = %v", code, called)
	}
}

func TestRunCommandTreatsCanceledContextAsNormalStop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	runTest := func(context.Context, string, string, string, time.Duration) error {
		called = true
		return errors.New("must not run")
	}
	runContinuous := func(context.Context, string, string, string) error {
		called = true
		return errors.New("must not run")
	}
	runManager := func(context.Context, string, string, string) error {
		called = true
		return errors.New("must not run")
	}

	code := runCommand(ctx, []string{
		"run",
		"--source", "192.0.2.10",
		"--camera", "192.0.2.20",
		"--rtsp", "rtsp://127.0.0.1:8554/test",
	}, runTest, runContinuous, runManager)
	if code != 0 || called {
		t.Fatalf("runCommand() = %d, runner called = %v", code, called)
	}
}

func TestRunCommandTreatsRunnerCancellationAsNormalStop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	called := false
	runTest := func(context.Context, string, string, string, time.Duration) error {
		called = true
		cancel()
		return context.Canceled
	}

	code := runCommand(ctx, []string{
		"test",
		"--source", "192.0.2.10",
		"--camera", "192.0.2.20",
		"--rtsp", "rtsp://127.0.0.1:8554/test",
		"--duration", "1s",
	}, runTest, nil, nil)
	if code != 0 || !called {
		t.Fatalf("runCommand() = %d, test runner called = %v", code, called)
	}
}

func TestRunCommandReportsShutdownErrorAfterContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	called := false
	runManager := func(context.Context, string, string, string) error {
		called = true
		cancel()
		return errors.New("shutdown deadline exceeded")
	}
	runTest := func(context.Context, string, string, string, time.Duration) error {
		t.Fatal("test runner called for serve command")
		return nil
	}
	runContinuous := func(context.Context, string, string, string) error {
		t.Fatal("single-camera runner called for serve command")
		return nil
	}

	code := runCommand(ctx, []string{"serve", "--source", "192.168.10.10"},
		runTest, runContinuous, runManager)
	if code != 1 || !called {
		t.Fatalf("runCommand() = %d, manager runner called = %v", code, called)
	}
}

func TestRunCommandUsesManagerForServe(t *testing.T) {
	called := false
	runTest := func(context.Context, string, string, string, time.Duration) error {
		t.Fatal("bounded runner called for serve command")
		return nil
	}
	runContinuous := func(context.Context, string, string, string) error {
		t.Fatal("single-camera runner called for serve command")
		return nil
	}
	runManager := func(_ context.Context, source, listenAddress, rtspAddress string) error {
		called = true
		if source != "192.168.10.10" || listenAddress != "127.0.0.1:8765" ||
			rtspAddress != "127.0.0.1:8554" {
			t.Fatalf("manager args = %q %q %q", source, listenAddress, rtspAddress)
		}
		return nil
	}

	code := runCommand(context.Background(), []string{"serve", "--source", "192.168.10.10"},
		runTest, runContinuous, runManager)
	if code != 0 || !called {
		t.Fatalf("runCommand() = %d, manager runner called = %v", code, called)
	}
}

func TestParseServeRequiresSourceOnly(t *testing.T) {
	config, err := parseCommandFlags("serve", []string{"--source", "192.168.10.10"})
	if err != nil {
		t.Fatalf("parseCommandFlags() error = %v", err)
	}
	if config.listenAddress != "127.0.0.1:8765" {
		t.Fatalf("serve listen address = %q", config.listenAddress)
	}
	if _, err := parseCommandFlags("serve", []string{"--source", "192.168.10.10", "--camera", "192.168.10.20"}); err == nil {
		t.Fatal("serve accepted a single-camera flag")
	}
	if _, err := parseCommandFlags("serve", []string{"--source", "192.168.10.10", "--rtsp-address", "127.0.0.1:8554"}); err == nil {
		t.Fatal("serve accepted an unknown flag")
	}
}

// A container sets its addresses in the environment, which the healthcheck
// reads too; a flag still wins.
func TestServeAddressesComeFromTheEnvironment(t *testing.T) {
	t.Setenv("NETVUE_LISTEN", "0.0.0.0:9765")
	t.Setenv("NETVUE_RTSP_LISTEN", "127.0.0.1:9554")
	config, err := parseCommandFlags("serve", []string{"--source", "192.168.10.10"})
	if err != nil || config.listenAddress != "0.0.0.0:9765" || config.rtspAddress != "127.0.0.1:9554" {
		t.Fatalf("addresses from the environment = %q %q (%v)", config.listenAddress, config.rtspAddress, err)
	}
	config, err = parseCommandFlags("serve", []string{"--source", "192.168.10.10", "--rtsp-listen", "127.0.0.1:7554"})
	if err != nil || config.rtspAddress != "127.0.0.1:7554" {
		t.Fatalf("flag over the environment = %q (%v)", config.rtspAddress, err)
	}
	for listen, want := range map[string]string{
		"": "http://127.0.0.1:8765/api/v1/status", "0.0.0.0:9765": "http://127.0.0.1:9765/api/v1/status",
		"127.0.0.1:8766": "http://127.0.0.1:8766/api/v1/status",
	} {
		t.Setenv("NETVUE_LISTEN", listen)
		if got, err := healthURL(); got != want || err != nil {
			t.Errorf("healthURL() with NETVUE_LISTEN=%q = %q (%v), want %q", listen, got, err, want)
		}
	}
	t.Setenv("NETVUE_LISTEN", "nonsense")
	if _, err := healthURL(); err == nil {
		t.Error("healthURL() accepted an invalid NETVUE_LISTEN")
	}
}

// A --listen on another port than the healthcheck's is reported at startup.
func TestServeWarnsWhenTheHealthcheckMissesTheAPI(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	runManager := func(context.Context, string, string, string) error { return nil }
	for _, test := range []struct {
		env, flag string
		warned    bool
	}{
		{"", "", false}, {"0.0.0.0:9765", "", false}, {"", "0.0.0.0:8765", false},
		{"", "127.0.0.1:9765", true}, {"127.0.0.1:9765", "127.0.0.1:8765", true},
		{"nonsense", "127.0.0.1:8765", true},
	} {
		logs.Reset()
		t.Setenv("NETVUE_LISTEN", test.env)
		args := []string{"serve", "--source", "192.0.2.10"}
		if test.flag != "" {
			args = append(args, "--listen", test.flag)
		}
		code := runCommand(context.Background(), args, nil, nil, runManager)
		if warned := strings.Contains(logs.String(), "health check"); code != 0 || warned != test.warned {
			t.Errorf("NETVUE_LISTEN=%q --listen=%q: exit %d, warned %v, want %v", test.env, test.flag, code, warned, test.warned)
		}
	}
}

func TestHealthcheckFollowsTheBridgeStatus(t *testing.T) {
	status := http.StatusOK
	t.Setenv("NETVUE_API_TOKEN_FILE", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/status" {
			t.Errorf("healthcheck path = %q", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("healthcheck Authorization = %q without a token file", got)
		}
		w.WriteHeader(status)
	}))
	defer server.Close()
	t.Setenv("NETVUE_LISTEN", strings.TrimPrefix(server.URL, "http://"))
	unused := func(context.Context, string, string, string) error { t.Fatal("manager started"); return nil }

	if code := runCommand(context.Background(), []string{"healthcheck"}, nil, nil, unused); code != 0 {
		t.Fatalf("healthy bridge exit code = %d", code)
	}
	status = http.StatusServiceUnavailable
	if code := runCommand(context.Background(), []string{"healthcheck"}, nil, nil, unused); code != 1 {
		t.Fatalf("unhealthy bridge exit code = %d", code)
	}
	server.Close()
	if code := runCommand(context.Background(), []string{"healthcheck"}, nil, nil, unused); code != 1 {
		t.Fatalf("unreachable bridge exit code = %d", code)
	}
}

// The Home Assistant OS app's announcement: sent to the Supervisor once the
// bridge answers, with the loopback address, the API's port and its token.
func TestAnnounceTellsTheSupervisorWhereTheBridgeAnswers(t *testing.T) {
	unused := func(context.Context, string, string, string) error { t.Fatal("manager started"); return nil }
	var failures atomic.Int32
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failures.Add(-1) >= 0 {
			w.WriteHeader(http.StatusServiceUnavailable) // still starting
		}
	}))
	defer bridge.Close()
	var posted []string
	answer := http.StatusOK
	supervisor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		posted = append(posted, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(body))
		w.WriteHeader(answer)
	}))
	defer supervisor.Close()
	previousURL, previousWait, previousRetry := supervisorURL, announceWait, announceRetry
	supervisorURL, announceWait, announceRetry = supervisor.URL, 2*time.Second, 10*time.Millisecond
	t.Cleanup(func() { supervisorURL, announceWait, announceRetry = previousURL, previousWait, previousRetry })
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(bridge.URL, "http://"))
	t.Setenv("NETVUE_LISTEN", "0.0.0.0:"+port)
	t.Setenv("NETVUE_API_TOKEN_FILE", "")
	run := func() int { return runCommand(context.Background(), []string{"announce"}, nil, nil, unused) }

	// Outside Home Assistant OS: nothing is sent.
	t.Setenv("SUPERVISOR_TOKEN", "")
	if code := run(); code != 1 || len(posted) != 0 {
		t.Fatalf("without a Supervisor: exit %d, posted %v", code, posted)
	}
	t.Setenv("SUPERVISOR_TOKEN", "supervisor-secret")
	failures.Store(2)
	if code := run(); code != 0 {
		t.Fatalf("exit %d", code)
	}
	want := `POST /discovery Bearer supervisor-secret {"config":{"host":"127.0.0.1","port":` + port + `},"service":"netvue_bridge"}`
	if len(posted) != 1 || posted[0] != want {
		t.Fatalf("posted %q, want %q", posted, want)
	}
	// With the app's API token: Home Assistant needs it too.
	tokenFile := filepath.Join(t.TempDir(), "api_token")
	if err := os.WriteFile(tokenFile, []byte("app-token-0123456789\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NETVUE_API_TOKEN_FILE", tokenFile)
	if code := run(); code != 0 || !strings.Contains(posted[len(posted)-1], `"api_token":"app-token-0123456789"`) {
		t.Fatalf("with a token: exit %d, posted %q", code, posted[len(posted)-1])
	}
	// The Supervisor refuses (a service missing from the app's config): said, not hidden.
	answer = http.StatusForbidden
	if code := run(); code != 1 {
		t.Fatalf("refused by the Supervisor: exit %d", code)
	}
	// A bridge that never answers is not announced.
	count := len(posted)
	bridge.Close()
	announceWait = 50 * time.Millisecond
	if code := run(); code != 1 || len(posted) != count {
		t.Fatalf("bridge down: exit %d, posted %d more", code, len(posted)-count)
	}
}

func TestHealthcheckSendsTheAPIToken(t *testing.T) {
	const token = "0123456789abcdef-token"
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NETVUE_API_TOKEN_FILE", path)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer server.Close()
	t.Setenv("NETVUE_LISTEN", strings.TrimPrefix(server.URL, "http://"))
	if code := runCommand(context.Background(), []string{"healthcheck"}, nil, nil, nil); code != 0 {
		t.Fatalf("healthcheck with token exit code = %d", code)
	}
	t.Setenv("NETVUE_API_TOKEN_FILE", filepath.Join(t.TempDir(), "missing"))
	if code := runCommand(context.Background(), []string{"healthcheck"}, nil, nil, nil); code != 1 {
		t.Fatalf("healthcheck with a missing token file exit code = %d", code)
	}
}
