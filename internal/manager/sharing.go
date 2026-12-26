package manager

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mtx26/netvue-bridge/internal/cloud"
)

// errNotShared: leaving a camera the serving account owns.
var errNotShared = errors.New("not_shared")

var (
	localePattern = regexp.MustCompile(`^[a-z]{2}$`)
	// The cloud's share ids are numbers (Real).
	shareIDPattern = regexp.MustCompile(`^[0-9]{1,19}$`)
)

// passwordAccepted is the app's rule for a new account: 8 characters at
// least, with an ASCII uppercase letter, lowercase letter and digit (APK).
func passwordAccepted(password string) bool {
	var upper, lower, digit bool
	for _, r := range password {
		upper = upper || 'A' <= r && r <= 'Z'
		lower = lower || 'a' <= r && r <= 'z'
		digit = digit || '0' <= r && r <= '9'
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
	case errors.Is(err, cloud.ErrSignUpRefused):
		slog.Warn("Netvue sign-up refused", "error", err)
		writeAPIError(w, http.StatusUnprocessableEntity, "netvue_signup_refused")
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

// handlePasswordReset has Netvue e-mail its reset link for an e-mail, known
// to the bridge or not. The bridge keeps nothing: the new password, chosen
// on Netvue's page, comes back through PUT /cloud/accounts.
func (manager *Manager) handlePasswordReset(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Email string `json:"email"`
	}
	if !decodeJSONRequest(w, r, &request, "invalid password reset request") {
		return
	}
	email := strings.TrimSpace(request.Email)
	if email == "" {
		writeAPIError(w, http.StatusBadRequest, "email is required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), manager.cloudLogin)
	defer cancel()
	switch err := cloud.NewClient(cloud.NewAccount(email, ""), manager.cloudEndpoints, manager.cloudHTTP).ResetPassword(ctx); {
	case errors.Is(err, cloud.ErrNoSuchUser):
		writeAPIError(w, http.StatusNotFound, "netvue_no_account")
	case err != nil:
		slog.Warn("Netvue password reset failed", "error", err)
		writeAPIError(w, http.StatusBadGateway, "netvue_unreachable")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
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

// shareOperation runs operate on the share the path names, which must be one
// of the camera's: the cloud's own routes name a share without its camera.
func (manager *Manager) shareOperation(r *http.Request,
	operate func(client *cloud.Client, ctx context.Context, device cloud.Device, id string) error) error {
	id := r.PathValue("id")
	return manager.ownerOperation(r, func(ctx context.Context, client *cloud.Client, device cloud.Device) error {
		// After the camera and its owner: their refusals come first, as for the list.
		if !shareIDPattern.MatchString(id) {
			return cloud.ErrUnknownShare
		}
		shares, err := client.Shares(ctx, device)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(shares, func(share cloud.Share) bool { return share.ID == id }) {
			return cloud.ErrUnknownShare
		}
		return operate(client, ctx, device, id)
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
		writeAPIError(w, http.StatusBadRequest, "user_required")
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
	err := manager.shareOperation(r, func(client *cloud.Client, ctx context.Context, device cloud.Device, id string) error {
		return client.SetShareEnabled(ctx, device, id, *request.Enabled)
	})
	if err != nil {
		writeCloudError(w, err, "share", "change")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (manager *Manager) handleStopShare(w http.ResponseWriter, r *http.Request) {
	err := manager.shareOperation(r, (*cloud.Client).StopShare)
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
