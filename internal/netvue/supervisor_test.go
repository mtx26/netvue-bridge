package netvue

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"
)

type testNetworkError struct{}

func (testNetworkError) Error() string   { return "temporary network error" }
func (testNetworkError) Timeout() bool   { return true }
func (testNetworkError) Temporary() bool { return true }

func TestRetryableSessionErrorClassification(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "discovery timeout", err: ErrDiscoveryTimeout, want: true},
		{name: "connection closed", err: ErrConnectionClosed, want: true},
		{name: "video interrupted", err: ErrStreamInterrupted, want: true},
		{name: "video startup", err: ErrVideoNotReady, want: true},
		{name: "RTSP EOF", err: io.EOF, want: true},
		{name: "network timeout", err: testNetworkError{}, want: true},
		{name: "authentication rejected", err: ErrAuthenticationRejected},
		{name: "protocol error", err: ErrProtocol},
		{name: "invalid media", err: ErrMediaFrame},
		{name: "critical publisher error", err: ErrVideoFatal},
		{name: "unknown error", err: errors.New("unknown")},
		{name: "canceled", err: context.Canceled},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := retryableSessionError(test.err); got != test.want {
				t.Fatalf("retryableSessionError(%v) = %v, want %v", test.err, got, test.want)
			}
		})
	}
}

func TestRetryableSessionErrorFatalTakesPrecedenceOverRetryableCause(t *testing.T) {
	for _, fatal := range []error{ErrAuthenticationRejected, ErrProtocol, ErrMediaFrame, ErrVideoFatal} {
		err := errors.Join(fatal, io.EOF, testNetworkError{})
		if retryableSessionError(err) {
			t.Errorf("%v combined with a retryable cause was classified as retryable", fatal)
		}
	}
}

func TestRetryableSessionErrorBlocksMalformedURL(t *testing.T) {
	err := &url.Error{Op: "parse", URL: "rtsp://[", Err: errors.New("missing bracket")}
	if retryableSessionError(err) {
		t.Fatal("malformed RTSP URL was classified as retryable")
	}
}

func TestRetryableSessionErrorRecognizesRTSPNetworkCause(t *testing.T) {
	err := errors.Join(ErrVideoStartup, &net.OpError{
		Op:  "dial",
		Net: "tcp",
		Err: testNetworkError{},
	})
	if !retryableSessionError(err) {
		t.Fatal("RTSP network failure was not classified as retryable")
	}
}

func TestSessionDurationAcceptsUnboundedPositiveDurations(t *testing.T) {
	for _, duration := range []time.Duration{
		0,
		time.Second,
		25 * time.Hour,
		time.Duration(1<<63 - 1),
	} {
		if err := validateSessionDuration(duration); err != nil {
			t.Fatalf("validateSessionDuration(%s) = %v", duration, err)
		}
	}
	for _, duration := range []time.Duration{-time.Nanosecond, -time.Second} {
		if err := validateSessionDuration(duration); !errors.Is(err, ErrProtocol) {
			t.Fatalf("validateSessionDuration(%s) = %v, want ErrProtocol", duration, err)
		}
	}
}

func TestRunSessionRejectsInvalidConfigBeforeServingRTSP(t *testing.T) {
	// Port 1 cannot be served: the configuration error must come first.
	err := RunSession(context.Background(), "not-an-ip", "192.0.2.20", "rtsp://127.0.0.1:1/test", 0)
	if err == nil || retryableSessionError(err) || errors.Is(err, ErrVideoFatal) {
		t.Fatalf("RunSession() error = %v, want invalid configuration before serving RTSP", err)
	}
}

func TestNextBackoffDoublesAndCaps(t *testing.T) {
	delay := time.Second
	want := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 10 * time.Second, 10 * time.Second}
	for _, expected := range want {
		delay = nextBackoff(delay, 10*time.Second)
		if delay != expected {
			t.Fatalf("nextBackoff() = %s, want %s", delay, expected)
		}
	}
}

func TestJitterDelayStaysWithinBoundedBackoff(t *testing.T) {
	for range 100 {
		delay := jitterDelay(30 * time.Second)
		if delay < 22500*time.Millisecond || delay > 30*time.Second {
			t.Fatalf("jittered delay %s is outside its bounds", delay)
		}
	}
}

func TestSuperviseResetsBackoffOnlyAfterPublishingRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	policy := retryPolicy{
		initialDelay: time.Millisecond,
		maxDelay:     8 * time.Millisecond,
		stableAfter:  30 * time.Second,
	}
	start := time.Date(2026, 12, 15, 19, 0, 0, 0, time.UTC)
	publish := func(observe func(SessionEvent), span time.Duration) {
		observe(SessionEvent{FrameAt: start})
		observe(SessionEvent{FrameAt: start.Add(span)})
	}
	var attempts, observed int
	var delays []time.Duration
	run := func(_ context.Context, observe func(SessionEvent)) error {
		attempts++
		switch attempts {
		case 1, 2:
			return ErrDiscoveryTimeout
		case 3:
			publish(observe, policy.stableAfter-time.Second)
			return ErrStreamInterrupted
		case 4:
			publish(observe, policy.stableAfter)
			return ErrStreamInterrupted
		case 5:
			return ErrCameraError
		default:
			cancel()
			return context.Canceled
		}
	}
	wait := func(ctx context.Context, delay time.Duration) bool {
		delays = append(delays, delay)
		return ctx.Err() == nil
	}
	observe := func(event SessionEvent) {
		if !event.FrameAt.IsZero() {
			observed++
		}
	}

	if err := superviseObserved(ctx, slog.Default(), run, policy, wait, observe); err != nil {
		t.Fatalf("superviseObserved() error = %v", err)
	}
	if attempts != 6 || observed != 4 {
		t.Fatalf("session attempts = %d, frame events = %d, want 6 and 4", attempts, observed)
	}
	// Failures before publication and a too short publication keep backing
	// off; a session that published for stableAfter retries after
	// initialDelay, and the next session is measured from scratch.
	want := []time.Duration{
		time.Millisecond, 2 * time.Millisecond, 4 * time.Millisecond, time.Millisecond, 2 * time.Millisecond,
	}
	if fmt.Sprint(delays) != fmt.Sprint(want) {
		t.Fatalf("retry delays = %v, want %v", delays, want)
	}
}

func TestSuperviseReturnsAfterSuccessfulReconnect(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	attempts := 0
	waited := 0
	err := supervise(context.Background(), "192.168.10.20", func(context.Context) error {
		attempts++
		if attempts == 1 {
			return atStage("camera connection", fmt.Errorf("%w: secret", io.EOF))
		}
		return nil
	}, retryPolicy{initialDelay: time.Millisecond, maxDelay: time.Second}, func(context.Context, time.Duration) bool {
		waited++
		return true
	})
	if err != nil || attempts != 2 || waited != 1 {
		t.Fatalf("supervise() = %v, attempts = %d, waits = %d", err, attempts, waited)
	}
	if !strings.Contains(logs.String(), "Connection error [camera connection]") ||
		!strings.Contains(logs.String(), "192.168.10.20") || strings.Contains(logs.String(), "secret") {
		t.Fatalf("unsafe or missing retry diagnostic: %s", logs.String())
	}
}

func TestSuperviseStopsOnFatalErrors(t *testing.T) {
	for _, failure := range []error{ErrAuthenticationRejected, ErrProtocol, ErrMediaFrame, ErrVideoFatal} {
		t.Run(failure.Error(), func(t *testing.T) {
			attempts := 0
			waited := false
			err := supervise(context.Background(), "192.168.10.20", func(context.Context) error {
				attempts++
				return failure
			}, retryPolicy{initialDelay: time.Millisecond, maxDelay: time.Second}, func(context.Context, time.Duration) bool {
				waited = true
				return true
			})
			if !errors.Is(err, failure) || attempts != 1 || waited {
				t.Fatalf("supervise() = %v, attempts = %d, waited = %v", err, attempts, waited)
			}
		})
	}
}

func TestSuperviseStopsDuringBackoff(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	timer := time.AfterFunc(5*time.Millisecond, cancel)
	defer timer.Stop()
	attempts := 0
	started := time.Now()
	err := supervise(ctx, "192.168.10.20", func(context.Context) error {
		attempts++
		return ErrDiscoveryTimeout
	}, retryPolicy{initialDelay: time.Hour, maxDelay: time.Hour}, waitForRetry)
	if err != nil || attempts != 1 {
		t.Fatalf("supervise() = %v, attempts = %d", err, attempts)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("supervisor took %s to stop during backoff", elapsed)
	}
}

func supervise(
	ctx context.Context,
	target string,
	runSession func(context.Context) error,
	policy retryPolicy,
	wait func(context.Context, time.Duration) bool,
) error {
	run := func(ctx context.Context, _ func(SessionEvent)) error { return runSession(ctx) }
	return superviseObserved(ctx, slog.With("camera", target), run, policy, wait, nil)
}
