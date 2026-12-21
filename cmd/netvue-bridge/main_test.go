package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
