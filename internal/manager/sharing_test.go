package manager

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mtx26/netvue-bridge/internal/cloud/cloudtest"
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
	// The app's classes are ASCII: É, é and ٣ count for none of them.
	for _, password := range []string{"short1A", "alllower1", "ALLUPPER1", "NoDigitsHere",
		"éxemplÉ2026", "ÉXEMPLE2026é", "Exemple٣٣٣٣"} {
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
	if locale := fake.SignUpLocale("new@example.com"); locale != "en" {
		t.Errorf("default locale sent %q, want en", locale)
	}
	signUp(t, manager, "french@example.com", "Exemple2026", "fr", http.StatusOK)
	if locale := fake.SignUpLocale("french@example.com"); locale != "fr" {
		t.Errorf("locale sent %q, want fr", locale)
	}
}

// A refusal of the cloud is not its outage: each has its own answer, and
// neither keeps the account.
func TestSignUpRefusedOrCloudDown(t *testing.T) {
	fake := newFakeCloud(t)
	manager := newCloudManager(t, fake)
	fake.FailNext(http.StatusBadRequest)
	if reply := signUp(t, manager, "new@example.com", "Exemple2026", "fr", http.StatusUnprocessableEntity); reply["error"] != "netvue_signup_refused" {
		t.Errorf("refused: reply %v", reply)
	}
	fake.FailNext(http.StatusTooManyRequests)
	if reply := signUp(t, manager, "new@example.com", "Exemple2026", "fr", http.StatusBadGateway); reply["error"] != "netvue_unreachable" {
		t.Errorf("too many requests: reply %v", reply)
	}
	fake.SetDown(true)
	if reply := signUp(t, manager, "new@example.com", "Exemple2026", "fr", http.StatusBadGateway); reply["error"] != "netvue_unreachable" {
		t.Errorf("down: reply %v", reply)
	}
	fake.SetDown(false)
	if status, _ := cloudStatus(t, manager); len(status.Accounts) != 0 {
		t.Errorf("accounts %+v", status.Accounts)
	}
	if fake.LoginAttempts("new@example.com") != 0 {
		t.Error("a failed sign-up logged in")
	}
}

// The sign-up, share and leave routes log neither a password, its MD5, a
// token nor who is invited.
func TestSharingSecretsNeverInLogs(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	const password = "Exemple2026"
	signUp(t, manager, "new@example.com", password, "fr", http.StatusOK)
	signUp(t, manager, "new@example.com", password, "fr", http.StatusConflict)
	fake.FailNext(http.StatusBadRequest)
	signUp(t, manager, "other@example.com", password, "fr", http.StatusUnprocessableEntity)
	fake.SetDown(true)
	signUp(t, manager, "other@example.com", password, "fr", http.StatusBadGateway)
	shareRequest(t, manager, http.MethodPost, sharesPath, `{"user":"guest@example.com"}`, http.StatusBadGateway)
	shareRequest(t, manager, http.MethodGet, sharesPath, "", http.StatusBadGateway)
	shareRequest(t, manager, http.MethodDelete, sharesPath+"/7001", "", http.StatusBadGateway)
	shareRequest(t, manager, http.MethodPost, "/api/v1/cameras/192.168.10.20/cloud/leave", "", http.StatusBadGateway)
	fake.SetDown(false)
	shareRequest(t, manager, http.MethodPost, sharesPath, `{"user":"nobody@example.com"}`, http.StatusUnprocessableEntity)
	shareRequest(t, manager, http.MethodPost, sharesPath, `{"user":"guest@example.com"}`, http.StatusCreated)

	if logs.Len() == 0 {
		t.Fatal("nothing was logged: the failures should be")
	}
	sum := md5.Sum([]byte(password))
	for _, secret := range []string{password, hex.EncodeToString(sum[:]), "token-", "new@example.com",
		"other@example.com", "guest@example.com", "nobody@example.com", "guest_b"} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("logs hold %q:\n%s", secret, logs.String())
		}
	}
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
	if reply := shareRequest(t, manager, http.MethodPost, sharesPath, `{"user":"  "}`, http.StatusBadRequest); reply["error"] != "user_required" {
		t.Errorf("blank user: reply %v", reply)
	}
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

// A camera that no account of the bridge lists is said so, not as a setting
// the camera lacks.
func TestSharingCameraNotServed(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	addSerialCamera(t, manager, "192.168.10.21", "garden", "SN2")
	if _, _, err := manager.AddCamera("192.168.10.22", "shed", qualityHD); err != nil { // no serial yet
		t.Fatal(err)
	}
	for _, host := range []string{"192.168.10.21", "192.168.10.22"} {
		for method, path := range map[string]string{http.MethodGet: "shares", http.MethodPost: "leave"} {
			reply := shareRequest(t, manager, method, "/api/v1/cameras/"+host+"/cloud/"+path, "", http.StatusNotFound)
			if reply["error"] != "camera_not_served" {
				t.Errorf("%s %s %s: reply %v", method, host, path, reply)
			}
		}
		// A setting or a command of such a camera says the same.
		for path, body := range map[string]string{"settings/flip": `{"value":true}`, "commands/reboot": ""} {
			method := map[bool]string{true: http.MethodPut, false: http.MethodPost}[body != ""]
			reply := shareRequest(t, manager, method, "/api/v1/cameras/"+host+"/cloud/"+path, body, http.StatusNotFound)
			if reply["error"] != "camera_not_served" {
				t.Errorf("%s %s %s: reply %v", method, host, path, reply)
			}
		}
	}
	// A share id is looked at after the camera and its owner.
	if reply := shareRequest(t, manager, http.MethodDelete, "/api/v1/cameras/192.168.10.21/cloud/shares/abc", "",
		http.StatusNotFound); reply["error"] != "camera_not_served" {
		t.Errorf("bad id on a camera not served: reply %v", reply)
	}
}

// A share id that is not a number, or that is another camera's share, is
// refused before anything is changed.
func TestShareIDBelongsToTheCamera(t *testing.T) {
	fake := newFakeCloud(t)
	fake.AddCamera("SN1", ourCameras, "owner_a")
	fake.AddCamera("SN2", ourCameras, "owner_a")
	manager := ownerManager(t, fake)
	addSerialCamera(t, manager, "192.168.10.21", "garden", "SN2")
	other := "/api/v1/cameras/192.168.10.21/cloud/shares"
	added := shareRequest(t, manager, http.MethodPost, other, `{"user":"guest_b"}`, http.StatusCreated)
	id, _ := added["id"].(string)
	for _, bad := range []string{id, "abc", "12345678901234567890", "-1", "7001%20"} {
		for method, body := range map[string]string{http.MethodPut: `{"enabled":false}`, http.MethodDelete: ""} {
			if reply := shareRequest(t, manager, method, sharesPath+"/"+bad, body, http.StatusNotFound); reply["error"] != "unknown_share" {
				t.Errorf("%s %q: reply %v", method, bad, reply)
			}
		}
	}
	if views := fake.Shares("SN2"); len(views) != 1 || !views[0].Enabled {
		t.Errorf("the other camera's share changed: %+v", views)
	}
	shareRequest(t, manager, http.MethodPut, other+"/"+id, `{"enabled":false}`, http.StatusNoContent)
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

func TestPasswordReset(t *testing.T) {
	fake := newFakeCloud(t)
	manager := newCloudManager(t, fake)
	reset := func(body string, want int) string {
		t.Helper()
		var reply map[string]string
		_ = json.Unmarshal(request(t, manager.Handler(), http.MethodPost, "/api/v1/cloud/password-reset", body, want).Body.Bytes(), &reply)
		return reply["error"]
	}
	// An account the bridge does not have: Netvue alone knows it.
	reset(`{"email":" `+ownerEmail+` "}`, http.StatusNoContent)
	if reason := reset(`{"email":"nobody@example.com"}`, http.StatusNotFound); reason != "netvue_no_account" {
		t.Errorf("unknown e-mail: %q", reason)
	}
	reset(`{"email":" "}`, http.StatusBadRequest)
	fake.SetDown(true)
	if reason := reset(`{"email":"`+ownerEmail+`"}`, http.StatusBadGateway); reason != "netvue_unreachable" {
		t.Errorf("cloud down: %q", reason)
	}
}
