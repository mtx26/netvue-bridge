package manager

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/mtx26/netvue-bridge/internal/cloud"
)

// errNotShared: leaving a camera the serving account owns.
var errNotShared = errors.New("not_shared")

var localePattern = regexp.MustCompile(`^[a-z]{2}$`)

// passwordAccepted is the app's rule for a new account: 8 characters at
// least, with an uppercase letter, a lowercase letter and a digit (APK).
func passwordAccepted(password string) bool {
	var upper, lower, digit bool
	for _, r := range password {
		upper = upper || unicode.IsUpper(r)
		lower = lower || unicode.IsLower(r)
		digit = digit || unicode.IsDigit(r)
	}
	return len([]rune(password)) >= 8 && upper && lower && digit
}

// handleSignUp creates a Netvue account, then adds it as PUT
// /cloud/accounts does.
func (manager *Manager) handleSignUp(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		Locale   string `json:"locale"`
	}
	if !decodeJSONRequest(w, r, &request, "invalid sign-up request") {
		return
	}
	if manager.camerasFile == "" {
		writeAPIError(w, http.StatusBadRequest, "a data directory is required")
		return
	}
	email := strings.TrimSpace(request.Email)
	locale := request.Locale
	if locale == "" {
		locale = "en"
	}
	switch {
	case email == "":
		writeAPIError(w, http.StatusBadRequest, "email and password are required")
		return
	case !localePattern.MatchString(locale):
		writeAPIError(w, http.StatusBadRequest, "locale must be two lowercase letters")
		return
	case !passwordAccepted(request.Password):
		writeAPIError(w, http.StatusBadRequest, "password_rule")
		return
	}
	saved := cloud.NewAccount(email, request.Password)
	ctx, cancel := context.WithTimeout(r.Context(), manager.cloudLogin)
	defer cancel()
	switch err := cloud.NewClient(saved, manager.cloudEndpoints, manager.cloudHTTP).SignUp(ctx, locale); {
	case errors.Is(err, cloud.ErrAccountExists):
		writeAPIError(w, http.StatusConflict, "netvue_account_exists")
		return
	case err != nil:
		slog.Warn("Netvue sign-up failed", "error", err)
		writeAPIError(w, http.StatusBadGateway, "netvue_unreachable")
		return
	}
	// As the app, which waits a second before its first login.
	select {
	case <-time.After(manager.signUpSettle):
	case <-ctx.Done():
	}
	manager.addAccount(ctx, w, saved)
}

// ownerOperation runs operate with the account that serves the camera,
// which must own it: only the owner manages its shares.
func (manager *Manager) ownerOperation(r *http.Request,
	operate func(ctx context.Context, client *cloud.Client, device cloud.Device) error) error {
	ctx, cancel := context.WithTimeout(r.Context(), manager.cloudLogin)
	defer cancel()
	return manager.cloudCamera(ctx, r.PathValue("host"), func(account *cloudAccount, device cloud.Device, owner bool) error {
		if !owner {
			return errOwnerOnly
		}
		return operate(ctx, account.client, device)
	})
}

func (manager *Manager) handleGetShares(w http.ResponseWriter, r *http.Request) {
	var shares []cloud.Share
	err := manager.ownerOperation(r, func(ctx context.Context, client *cloud.Client, device cloud.Device) (err error) {
		shares, err = client.Shares(ctx, device)
		return err
	})
	if err != nil {
		writeCloudError(w, err, "share", "list")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"shares": shares})
}

func (manager *Manager) handleAddShare(w http.ResponseWriter, r *http.Request) {
	var request struct {
		User string `json:"user"`
	}
	if !decodeJSONRequest(w, r, &request, "invalid share request") {
		return
	}
	// A user name or an e-mail.
	user := strings.TrimSpace(request.User)
	if user == "" || len(user) > 254 {
		writeAPIError(w, http.StatusBadRequest, "a user name or an e-mail is required")
		return
	}
	var share cloud.Share
	err := manager.ownerOperation(r, func(ctx context.Context, client *cloud.Client, device cloud.Device) (err error) {
		share, err = client.Share(ctx, device, user)
		return err
	})
	if err != nil {
		writeCloudError(w, err, "share", "add")
		return
	}
	writeJSON(w, http.StatusCreated, share)
}

func (manager *Manager) handleSetShare(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Enabled *bool `json:"enabled"`
	}
	if !decodeJSONRequest(w, r, &request, "invalid share request") {
		return
	}
	if request.Enabled == nil {
		writeAPIError(w, http.StatusBadRequest, "enabled is required")
		return
	}
	err := manager.ownerOperation(r, func(ctx context.Context, client *cloud.Client, device cloud.Device) error {
		return client.SetShareEnabled(ctx, device, r.PathValue("id"), *request.Enabled)
	})
	if err != nil {
		writeCloudError(w, err, "share", "change")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (manager *Manager) handleStopShare(w http.ResponseWriter, r *http.Request) {
	err := manager.ownerOperation(r, func(ctx context.Context, client *cloud.Client, device cloud.Device) error {
		return client.StopShare(ctx, device, r.PathValue("id"))
	})
	if err != nil {
		writeCloudError(w, err, "share", "stop")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleLeaveShare removes the camera from the account that serves it, which
// must not own it; another account may serve it after the next read.
func (manager *Manager) handleLeaveShare(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), manager.cloudLogin)
	defer cancel()
	err := manager.cloudCamera(ctx, r.PathValue("host"), func(account *cloudAccount, device cloud.Device, owner bool) error {
		if owner {
			return errNotShared
		}
		if err := account.client.LeaveShare(ctx, device); err != nil {
			return err
		}
		manager.cloud.mu.Lock()
		delete(manager.cloud.cameras, strings.ToUpper(device.Serial))
		manager.cloud.mu.Unlock()
		return nil
	})
	if err != nil {
		writeCloudError(w, err, "share", "leave")
		return
	}
	manager.wakeCloud()
	w.WriteHeader(http.StatusNoContent)
}
