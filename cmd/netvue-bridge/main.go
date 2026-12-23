package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mtx26/netvue-bridge/internal/manager"
	"github.com/mtx26/netvue-bridge/internal/netvue"
)

func main() {
	os.Exit(run())
}

func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runCommand(ctx, os.Args[1:], netvue.RunSession, netvue.RunContinuous, manager.Run)
}

type commandConfig struct {
	source        string
	camera        string
	rtspURL       string
	listenAddress string
	rtspAddress   string
	duration      time.Duration
}

func runCommand(
	ctx context.Context,
	args []string,
	runTest func(context.Context, string, string, string, time.Duration) error,
	runContinuous func(context.Context, string, string, string) error,
	runManager func(context.Context, string, string, string) error,
) int {
	if len(args) == 0 {
		printUsage(os.Stderr)
		return 2
	}

	command := args[0]
	if command == "announce" {
		return announce(ctx)
	}
	if command == "healthcheck" {
		url, err := healthURL()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return checkHealth(ctx, url)
	}
	if command != "test" && command != "run" && command != "serve" {
		printUsage(os.Stderr)
		return 2
	}
	config, err := parseCommandFlags(command, args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if ctx.Err() != nil {
		return 0
	}

	slog.Info("Netvue bridge starting", "command", command, "version", manager.Version)
	if command == "test" {
		err = runTest(ctx, config.source, config.camera, config.rtspURL, config.duration)
	} else if command == "run" {
		err = runContinuous(ctx, config.source, config.camera, config.rtspURL)
	} else {
		warnUnhealthyListen(config.listenAddress)
		err = runManager(ctx, config.source, config.listenAddress, config.rtspAddress)
	}
	if err != nil {
		if ctx.Err() != nil && errors.Is(err, context.Canceled) {
			return 0
		}
		if command == "serve" {
			slog.Error("Netvue service stopped", "error", err)
		} else {
			slog.Error("Netvue service stopped", "error", netvue.SessionDiagnostic(err))
		}
		return 1
	}
	if command == "serve" {
		slog.Info("Netvue camera manager stopped")
	} else {
		slog.Info("Netvue service stopped", "camera", config.camera)
	}
	return 0
}

func parseCommandFlags(command string, args []string) (commandConfig, error) {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	flags.Usage = func() {
		switch command {
		case "serve":
			fmt.Fprint(flags.Output(), "usage: netvue-bridge serve --source IPv4")
		default:
			fmt.Fprintf(flags.Output(), "usage: netvue-bridge %s --source IPv4 --camera IPv4 --rtsp URL", command)
			if command == "test" {
				fmt.Fprint(flags.Output(), " --duration 15s")
			}
		}
		fmt.Fprintln(flags.Output())
		flags.PrintDefaults()
	}

	var config commandConfig
	flags.StringVar(&config.source, "source", "", "local LAN IPv4 address")
	if command == "serve" {
		flags.StringVar(&config.listenAddress, "listen", cmp.Or(os.Getenv(listenEnv), defaultListen),
			"control API address, 127.0.0.1 or all interfaces (the latter only with NETVUE_API_TOKEN_FILE); default "+listenEnv+" or "+defaultListen)
		flags.StringVar(&config.rtspAddress, "rtsp-listen", cmp.Or(os.Getenv(rtspListenEnv), defaultRTSPListen),
			"RTSP address, 127.0.0.1 or all interfaces (the latter only with NETVUE_API_TOKEN_FILE); default "+rtspListenEnv+" or "+defaultRTSPListen)
	} else {
		flags.StringVar(&config.camera, "camera", "", "Netvue camera IPv4 address")
		flags.StringVar(&config.rtspURL, "rtsp", "", "loopback RTSP URL where the bridge serves the stream")
	}
	if command == "test" {
		flags.DurationVar(&config.duration, "duration", 0, "positive test session duration")
	}
	if err := flags.Parse(args); err != nil {
		return commandConfig{}, err
	}
	if flags.NArg() != 0 || config.source == "" {
		return commandConfig{}, errors.New("source address is required")
	}
	if command != "serve" && (config.camera == "" || config.rtspURL == "") {
		return commandConfig{}, errors.New("camera and RTSP URL flags are required")
	}
	if command == "test" && config.duration <= 0 {
		return commandConfig{}, errors.New("test duration must be positive")
	}
	return config, nil
}

// The addresses of serve, also read from the environment: a container sets
// them there, so that its healthcheck finds the API too.
const (
	listenEnv         = "NETVUE_LISTEN"
	rtspListenEnv     = "NETVUE_RTSP_LISTEN"
	defaultListen     = "127.0.0.1:8765"
	defaultRTSPListen = "127.0.0.1:8554"
)

// warnUnhealthyListen warns when the API is not where the image's healthcheck
// looks for it: a --listen flag on another port than NETVUE_LISTEN.
func warnUnhealthyListen(listenAddress string) {
	_, port, err := net.SplitHostPort(listenAddress)
	if err != nil {
		return // refused with its reason by the manager
	}
	if url, err := healthURL(); err != nil {
		slog.Warn("The image health check will report the bridge unhealthy", "error", err)
	} else if !strings.HasPrefix(url, "http://"+net.JoinHostPort("127.0.0.1", port)+"/") {
		slog.Warn("Control API not on the port of "+listenEnv+": the image health check will report the bridge unhealthy",
			"listen", listenAddress, "health_check", url)
	}
}

// healthURL is the status of the bridge: the API listens on 127.0.0.1 or all
// interfaces, at the port of NETVUE_LISTEN.
func healthURL() (string, error) {
	_, port, err := net.SplitHostPort(cmp.Or(os.Getenv(listenEnv), defaultListen))
	if err != nil {
		return "", fmt.Errorf("invalid %s: %w", listenEnv, err)
	}
	return "http://" + net.JoinHostPort("127.0.0.1", port) + "/api/v1/status", nil
}

// checkHealth is the container healthcheck: the image has no curl, and a
// hung control API leaves Home Assistant and the restart policy blind.
func checkHealth(ctx context.Context, url string) int {
	// The healthcheck runs in the bridge's container, with its token file.
	token, err := manager.APIToken()
	if err == nil {
		err = bridgeAnswers(ctx, url, token)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func bridgeAnswers(ctx context.Context, url, token string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("bridge status: %s", response.Status)
	}
	return nil
}

// The Home Assistant Supervisor as an app reaches it, and how long announce
// waits for the bridge; variables for the tests.
var (
	supervisorURL = "http://supervisor"
	announceWait  = time.Minute
	announceRetry = time.Second
)

// announce is run by the Home Assistant OS app next to serve: once the bridge
// answers, it gives the Supervisor's discovery the address where Home
// Assistant reaches it, and its API token if it has one. Home Assistant then
// offers the bridge by itself. The Supervisor keeps one announcement per app
// and replaces it when the address or the token changes.
func announce(ctx context.Context) int {
	if err := announceBridge(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "announce:", err)
		return 1
	}
	return 0
}

func announceBridge(ctx context.Context) error {
	supervisorToken := os.Getenv("SUPERVISOR_TOKEN")
	if supervisorToken == "" {
		return errors.New("SUPERVISOR_TOKEN is not set: not a Home Assistant app")
	}
	url, err := healthURL()
	if err != nil {
		return err
	}
	token, err := manager.APIToken()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, announceWait)
	defer cancel()
	for {
		if err = bridgeAnswers(ctx, url, token); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the bridge does not answer: %w", err)
		case <-time.After(announceRetry):
		}
	}
	// Home Assistant, on the host network as the app, reaches the bridge on
	// the loopback whatever NETVUE_LISTEN's address.
	_, portText, _ := net.SplitHostPort(cmp.Or(os.Getenv(listenEnv), defaultListen))
	port, err := strconv.Atoi(portText)
	if err != nil {
		return fmt.Errorf("invalid %s: %w", listenEnv, err)
	}
	config := map[string]any{"host": "127.0.0.1", "port": port}
	if token != "" {
		config["api_token"] = token
	}
	body, err := json.Marshal(map[string]any{"service": "netvue_bridge", "config": config})
	if err != nil {
		return err
	}
	// Its own time: a bridge slow to answer leaves none of the wait.
	postCtx, cancelPost := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancelPost()
	request, err := http.NewRequestWithContext(postCtx, http.MethodPost, supervisorURL+"/discovery", bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+supervisorToken)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("Supervisor discovery: %s", response.Status)
	}
	return nil
}

func printUsage(output *os.File) {
	fmt.Fprintln(output, "usage: netvue-bridge <test|run|serve|healthcheck|announce> [flags]")
	fmt.Fprintln(output, "use `netvue-bridge <test|run|serve> --help` for options")
}
