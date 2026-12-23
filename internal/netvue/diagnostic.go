package netvue

import (
	"context"
	"errors"
	"io"
	"net"
)

type diagnosticStage struct {
	stage string
	err   error
}

func (e *diagnosticStage) Error() string { return e.err.Error() }
func (e *diagnosticStage) Unwrap() error { return e.err }

type diagnosticReason struct {
	reason string
	err    error
}

func (e *diagnosticReason) Error() string { return e.err.Error() }
func (e *diagnosticReason) Unwrap() error { return e.err }

// Stages and reasons must be fixed strings, never data received from a peer.
func atStage(stage string, err error) error {
	var existing *diagnosticStage
	if errors.As(err, &existing) {
		return err
	}
	return &diagnosticStage{stage: stage, err: err}
}

func withReason(reason string, err error) error {
	return &diagnosticReason{reason: reason, err: err}
}

// SessionDiagnostic returns only locally defined text, not the underlying error.
func SessionDiagnostic(err error) string {
	var stage *diagnosticStage
	var reason *diagnosticReason
	errors.As(err, &stage)
	errors.As(err, &reason)
	_, category := classify(err, stage)
	if stage != nil {
		category += " [" + stage.stage + "]"
	}
	if reason != nil {
		category += ": " + reason.reason
	}
	return category
}

// SessionCause is the code of the failure, which programs read instead of the
// text of SessionDiagnostic: authentication_failed, camera_refused,
// connection_failed, relay_unavailable, invalid_data, video_interrupted,
// publication_failed or other.
func SessionCause(err error) string {
	var stage *diagnosticStage
	errors.As(err, &stage)
	cause, _ := classify(err, stage)
	return cause
}

func classify(err error, stage *diagnosticStage) (cause, category string) {
	var networkError net.Error
	switch {
	case errors.Is(err, ErrAuthenticationRejected):
		return "authentication_failed", "Camera authentication rejected"
	case errors.Is(err, ErrCameraError):
		return "camera_refused", "Camera reported an error"
	case errors.Is(err, ErrVideoFatal):
		return "publication_failed", "Video publication failed"
	case errors.Is(err, ErrRelayUnavailable):
		return "relay_unavailable", "Netvue relay unavailable"
	case errors.Is(err, ErrUnsupportedAudioParameters):
		return "invalid_data", "Unsupported Netvue audio parameters"
	case errors.Is(err, ErrAudioFrame):
		return "invalid_data", "Unsupported or malformed Netvue audio"
	case stage != nil && stage.stage == "H.264" && errors.Is(err, ErrProtocol):
		return "invalid_data", "Invalid H.264 data"
	case errors.Is(err, ErrMediaFrame):
		return "invalid_data", "Invalid Netvue media frame"
	case errors.Is(err, ErrLiveResponseVersion):
		return "invalid_data", "Unsupported Netvue LIVE response version"
	case errors.Is(err, ErrProtocol):
		return "invalid_data", "Invalid Netvue protocol data"
	case errors.Is(err, ErrVideoNotReady), errors.Is(err, ErrStreamInterrupted):
		return "video_interrupted", "Video stream not ready or interrupted"
	case errors.Is(err, ErrVideoStartup):
		return "video_interrupted", "Video publication startup failed"
	case errors.Is(err, ErrTalkback):
		return "other", "Talkback failed"
	case errors.Is(err, ErrDiscoveryTimeout), errors.Is(err, ErrConnectionClosed),
		errors.Is(err, ErrRelayUnreachable),
		errors.Is(err, context.DeadlineExceeded), errors.Is(err, io.EOF),
		errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.ErrClosedPipe),
		errors.Is(err, net.ErrClosed), errors.As(err, &networkError):
		return "connection_failed", "Connection error"
	case stage != nil && stage.stage == "H.264":
		return "other", "H.264 processing failed"
	default:
		return "other", "Unexpected camera session error"
	}
}
