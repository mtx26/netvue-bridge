package manager

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/mtx26/netvue-bridge/internal/cloud/cloudtest"
	"time"
)

func signUp(t *testing.T, manager *Manager, email, password, locale string, want int) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"email": email, "password": password, "locale": locale})
	result := request(t, manager.Handler(), http.MethodPost, "/api/v1/cloud/signup", string(body), want)
	var reply map[string]any
	_ = json.Unmarshal(result.Body.Bytes(), &reply)
	return reply
}

func TestSignUpAddsTheAccount(t *testing.T) {
	fake := newFakeCloud(t)
	manager := newCloudManager(t, fake)
	reply := signUp(t, manager, "new@example.com", "Exemple2026", "fr", http.StatusOK)
	if reply["email"] != "new@example.com" || reply["state"] != cloudConnected {
		t.Fatalf("reply %v", reply)
	}
	if saved := savedAccounts(t, manager); len(saved) != 1 || saved[0].Email != "new@example.com" {
		t.Fatalf("saved %+v", saved)
	}
	if status, _ := cloudStatus(t, manager); accountState(status, "new@example.com") != cloudConnected {
		t.Errorf("status %+v", status.Accounts)
	}
}

// The app's rule, checked before anything is sent.
func TestSignUpPasswordRule(t *testing.T) {
	fake := newFakeCloud(t)
	manager := newCloudManager(t, fake)
	for _, password := range []string{"short1A", "alllower1", "ALLUPPER1", "NoDigitsHere"} {
		if reply := signUp(t, manager, "new@example.com", password, "fr", http.StatusBadRequest); reply["error"] != "password_rule" {
			t.Errorf("%q: reply %v", password, reply)
		}
	}
	signUp(t, manager, "new@example.com", "Exemple2026", "fr-FR", http.StatusBadRequest)
	signUp(t, manager, "", "Exemple2026", "fr", http.StatusBadRequest)
	if fake.LoginAttempts("new@example.com") != 0 {
		t.Fatal("a refused sign-up reached the cloud")
	}
	// The locale defaults to English.
	signUp(t, manager, "new@example.com", "Exemple2026", "", http.StatusOK)
}

// As the app, the bridge lets Netvue settle the new account for a second
// before it logs in with it.
func TestSignUpWaitsBeforeTheLogin(t *testing.T) {
	manager := newCloudManager(t, newFakeCloud(t))
	manager.signUpSettle = 300 * time.Millisecond
	start := time.Now()
	signUp(t, manager, "new@example.com", "Exemple2026", "fr", http.StatusOK)
	if elapsed := time.Since(start); elapsed < manager.signUpSettle {
		t.Errorf("logged in %v after the sign-up, want at least %v", elapsed, manager.signUpSettle)
	}
}

func TestSignUpExistingEmail(t *testing.T) {
	fake := newFakeCloud(t)
	manager := newCloudManager(t, fake)
	if reply := signUp(t, manager, ownerEmail, "Exemple2026", "en", http.StatusConflict); reply["error"] != "netvue_account_exists" {
		t.Fatalf("reply %v", reply)
	}
	if status, _ := cloudStatus(t, manager); len(status.Accounts) != 0 {
		t.Errorf("accounts %+v", status.Accounts)
	}
}

const sharesPath = "/api/v1/cameras/192.168.10.20/cloud/shares"

func shareRequest(t *testing.T, manager *Manager, method, path, body string, want int) map[string]any {
	t.Helper()
	result := request(t, manager.Handler(), method, path, body, want)
	var reply map[string]any
	_ = json.Unmarshal(result.Body.Bytes(), &reply)
	return reply
}

func TestSharesThroughOwnerAccount(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	shareRequest(t, manager, http.MethodPost, sharesPath, `{"user":"  "}`, http.StatusBadRequest)
	added := shareRequest(t, manager, http.MethodPost, sharesPath, `{"user":" guest@example.com "}`, http.StatusCreated)
	id, _ := added["id"].(string)
	if id == "" || added["user"] != guestEmail || added["enabled"] != true {
		t.Fatalf("added %v", added)
	}
	listed := shareRequest(t, manager, http.MethodGet, sharesPath, "", http.StatusOK)
	if fmt.Sprint(listed["shares"]) != fmt.Sprint([]any{map[string]any{"id": id, "user": "guest_b", "enabled": true}}) {
		t.Fatalf("listed %v", listed)
	}
	shareRequest(t, manager, http.MethodPut, sharesPath+"/"+id, `{}`, http.StatusBadRequest)
	shareRequest(t, manager, http.MethodPut, sharesPath+"/"+id, `{"enabled":false}`, http.StatusNoContent)
	if views := fake.Shares("SN1"); len(views) != 1 || views[0] != (cloudtest.ShareView{User: "guest_b"}) {
		t.Fatalf("paused: %+v", views)
	}
	shareRequest(t, manager, http.MethodPut, sharesPath+"/"+id, `{"enabled":true}`, http.StatusNoContent)
	shareRequest(t, manager, http.MethodDelete, sharesPath+"/"+id, "", http.StatusNoContent)
	if views := fake.Shares("SN1"); len(views) != 0 {
		t.Fatalf("stopped: %+v", views)
	}
	if listed := shareRequest(t, manager, http.MethodGet, sharesPath, "", http.StatusOK); fmt.Sprint(listed["shares"]) != "[]" {
		t.Fatalf("empty list %v", listed)
	}
}

func guestManager(t *testing.T, fake *cloudtest.Cloud) *Manager {
	t.Helper()
	manager := newCloudManager(t, fake)
	addSerialCamera(t, manager, "192.168.10.20", "front", "SN1")
	putAccount(t, manager, guestEmail, guestPassword, http.StatusOK)
	if err := manager.readCloud(context.Background()); err != nil {
		t.Fatal(err)
	}
	return manager
}

func TestSharesRefusedThroughSharedAccount(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a", "guest_b")
	manager := guestManager(t, fake)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if reply := shareRequest(t, manager, method, sharesPath, `{"user":"someone"}`, http.StatusForbidden); reply["error"] != "owner_only" {
			t.Errorf("%s: reply %v", method, reply)
		}
	}
	shareRequest(t, manager, http.MethodGet, "/api/v1/cameras/192.168.10.99/cloud/shares", "", http.StatusNotFound)
}

func TestShareErrorsMapped(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	for user, want := range map[string][2]any{
		"nobody@example.com": {http.StatusUnprocessableEntity, "netvue_no_such_user"},
		"owner_a":            {http.StatusUnprocessableEntity, "own_account"},
	} {
		if reply := shareRequest(t, manager, http.MethodPost, sharesPath, `{"user":"`+user+`"}`, want[0].(int)); reply["error"] != want[1] {
			t.Errorf("%s: reply %v", user, reply)
		}
	}
	shareRequest(t, manager, http.MethodPost, sharesPath, `{"user":"guest_b"}`, http.StatusCreated)
	if reply := shareRequest(t, manager, http.MethodPost, sharesPath, `{"user":"guest_b"}`, http.StatusConflict); reply["error"] != "already_shared" {
		t.Errorf("twice: reply %v", reply)
	}
	// Stopped elsewhere meanwhile: gone, not the cloud unreachable.
	if reply := shareRequest(t, manager, http.MethodPut, sharesPath+"/9999", `{"enabled":false}`, http.StatusNotFound); reply["error"] != "unknown_share" {
		t.Errorf("pause an unknown share: reply %v", reply)
	}
	if reply := shareRequest(t, manager, http.MethodDelete, sharesPath+"/9999", "", http.StatusNotFound); reply["error"] != "unknown_share" {
		t.Errorf("stop an unknown share: reply %v", reply)
	}
}

func TestLeaveShare(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a", "guest_b")
	manager := guestManager(t, fake)
	if status, _ := cloudStatus(t, manager); status.Cameras[0].Cloud == nil {
		t.Fatal("the shared camera is not read")
	}
	shareRequest(t, manager, http.MethodPost, "/api/v1/cameras/192.168.10.20/cloud/leave", "", http.StatusNoContent)
	if status, _ := cloudStatus(t, manager); status.Cameras[0].Cloud != nil {
		t.Errorf("still read through the account: %+v", status.Cameras[0].Cloud)
	}
	if views := fake.Shares("SN1"); len(views) != 0 {
		t.Errorf("shares %+v", views)
	}

	owned := newFakeCloud(t)
	owned.AddCamera("SN1", ourCameras, "owner_a")
	if reply := shareRequest(t, ownerManager(t, owned), http.MethodPost, "/api/v1/cameras/192.168.10.20/cloud/leave", "",
		http.StatusConflict); reply["error"] != "not_shared" {
		t.Errorf("owned: reply %v", reply)
	}
}
