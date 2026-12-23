package netvue

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/url"
	"time"
)

type retryPolicy struct {
	initialDelay time.Duration
	maxDelay     time.Duration
	// stableAfter is how long a session must publish video for its failure to
	// retry after initialDelay again; failures before that keep backing off.
	stableAfter time.Duration
	jitter      func(time.Duration) time.Duration
}

var continuousRetryPolicy = retryPolicy{
	initialDelay: 2 * time.Second,
	maxDelay:     30 * time.Second,
	// On a camera on weak Wi-Fi, outages in keyframes-only mode came after 48 s
	// of images or more; one session in 44 had less than 30 s (#60).
	stableAfter: 30 * time.Second,
	jitter:      jitterDelay,
}

type SessionEvent struct {
	FrameAt time.Time
	// FrameRate is the published video cadence since the previous event, in
	// frames per second; zero on the first event of a session.
	FrameRate float64
	// BitrateKbps is the video bitrate received over the same interval.
	BitrateKbps float64
	// Width and Height are the published resolution; zero before the first SPS.
	Width, Height int
	// Error and Cause are SessionDiagnostic and SessionCause of a failed session.
	Error, Cause string
}

// RunContinuous retries recoverable session failures until ctx is canceled
// and serves the stream at rtspURL.
func RunContinuous(ctx context.Context, source, target, rtspURL string) error {
	if _, _, err := validateSessionAddresses(source, target); err != nil {
		return err
	}
	server, path, err := listenRTSPURL(rtspURL)
	if err != nil {
		return err
	}
	defer server.Close()
	output := RTSPOutput{Server: server, Path: path, Log: slog.With("camera", target, "stream", path)}
	return RunContinuousObserved(ctx, source, target, output, nil, nil, nil, QualityAuto)
}

// RunContinuousObserved binds talkback only to each active session and
// reports discoveries and session events without affecting the session.
func RunContinuousObserved(
	ctx context.Context,
	source, target string,
	output RTSPOutput,
	live *LiveTalkback,
	onDiscovery func(DiscoveryResult),
	observe func(SessionEvent),
	quality int,
) error {
	var cached camera
	// The publication outlives each session: a recoverable failure pauses it.
	publisher := newVideoPublisher(output)
	defer publisher.Close()
	runSession := func(ctx context.Context, observe func(SessionEvent)) error {
		return runSessionWithCachedCamera(
			ctx, source, target, publisher, 0, live, onDiscovery, &cached, observe, quality, false,
		)
	}
	return superviseObserved(ctx, output.logger(), runSession, output.retryPolicy(), waitForRetry, observe)
}

// RunSubStream supervises a second session of the camera: SD video only. With
// no audio it sends no Q5, whose effect on another session's talkback is unknown.
func RunSubStream(ctx context.Context, source, target string, output RTSPOutput, observe func(SessionEvent)) error {
	var cached camera
	publisher := newVideoPublisher(output)
	defer publisher.Close()
	runSession := func(ctx context.Context, observe func(SessionEvent)) error {
		return runSessionWithCachedCamera(
			ctx, source, target, publisher, 0, nil, nil, &cached, observe, QualitySD, true,
		)
	}
	return superviseObserved(ctx, output.logger(), runSession, output.retryPolicy(), waitForRetry, observe)
}

func jitterDelay(delay time.Duration) time.Duration {
	spread := delay / 4
	if spread <= 0 {
		return delay
	}
	return delay - time.Duration(rand.Int64N(int64(spread)+1))
}

func superviseObserved(
	ctx context.Context,
	log *slog.Logger,
	runSession func(context.Context, func(SessionEvent)) error,
	policy retryPolicy,
	wait func(context.Context, time.Duration) bool,
	observe func(SessionEvent),
) error {
	delay := policy.initialDelay
	for {
		if ctx.Err() != nil {
			return nil
		}
		var firstFrame, lastFrame time.Time
		err := runSession(ctx, func(event SessionEvent) {
			if !event.FrameAt.IsZero() {
				if firstFrame.IsZero() {
					firstFrame = event.FrameAt
				}
				lastFrame = event.FrameAt
			}
			if observe != nil {
				observe(event)
			}
		})
		if ctx.Err() != nil {
			return nil
		}
		if err == nil {
			return nil
		}
		if !retryableSessionError(err) {
			return err
		}
		if observe != nil {
			observe(SessionEvent{Error: SessionDiagnostic(err), Cause: SessionCause(err)})
		}
		if !firstFrame.IsZero() && lastFrame.Sub(firstFrame) >= policy.stableAfter {
			delay = policy.initialDelay
		}
		retryDelay := delay
		if policy.jitter != nil {
			retryDelay = policy.jitter(delay)
		}
		log.Warn("Camera session will retry", "error", SessionDiagnostic(err), "delay", retryDelay)
		if !wait(ctx, retryDelay) {
			return nil
		}
		delay = nextBackoff(delay, policy.maxDelay)
	}
}

func retryableSessionError(err error) bool {
	if errors.Is(err, ErrAuthenticationRejected) ||
		errors.Is(err, ErrRelayUnavailable) ||
		errors.Is(err, ErrProtocol) ||
		errors.Is(err, ErrMediaFrame) ||
		errors.Is(err, ErrVideoFatal) {
		return false
	}
	var urlError *url.Error
	if errors.As(err, &urlError) {
		return false
	}
	if errors.Is(err, ErrDiscoveryTimeout) ||
		errors.Is(err, ErrRelayUnreachable) ||
		errors.Is(err, ErrConnectionClosed) ||
		errors.Is(err, ErrCameraError) ||
		errors.Is(err, ErrStreamInterrupted) ||
		errors.Is(err, ErrVideoNotReady) ||
		errors.Is(err, ErrVideoStartup) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, io.ErrClosedPipe) ||
		errors.Is(err, net.ErrClosed) {
		return true
	}
	var networkError net.Error
	return errors.As(err, &networkError)
}

func nextBackoff(current, maximum time.Duration) time.Duration {
	if current >= maximum/2 {
		return maximum
	}
	return current * 2
}

func waitForRetry(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
