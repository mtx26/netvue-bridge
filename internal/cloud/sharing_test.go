package cloud

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"testing"
	"time"
)

// TestSignUpRequestMatchesTheApp: unsigned, the app's body and client id,
// replayed once after a wrong clock; ret 3, 4 and 5 all send the user to
// the sign-in.
func TestSignUpRequestMatchesTheApp(t *testing.T) {
	fake := newFakeREST(t)
	var bodies []string
	rets := []int{84, 0, 3, 4, 5}
	fake.mux.HandleFunc("POST /v1/users/v4", func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(data))
		if r.Header.Get("x-nvs-signature") != "" || r.Header.Get("x-nvs-userid") != "" {
			t.Error("the sign-up is signed")
		}
		if r.Header.Get("x-nvs-ucid") != AppUCID {
			t.Error("the sign-up does not send the app's client id")
		}
		ret := rets[0]
		rets = rets[1:]
		switch ret {
		case 0:
			fmt.Fprint(w, `{"userID":12345}`)
		case 84:
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, `{"ret":84,"msg":"{\"time\":%d}"}`, time.Now().Add(time.Hour).UnixMilli())
		default:
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, `{"ret":%d,"msg":"taken"}`, ret)
		}
	})
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	if err := client.SignUp(context.Background(), "fr"); err != nil {
		t.Fatal(err)
	}
	want := `{"email":"someone@example.com","locale":"fr","password":"5f4dcc3b5aa765d61d8327deb882cf99","phone":""}`
	if len(bodies) != 2 || bodies[0] != want || bodies[1] != want {
		t.Fatalf("bodies = %q, want twice %s", bodies, want)
	}
	for _, ret := range []int{3, 4, 5} {
		if err := client.SignUp(context.Background(), "fr"); !errors.Is(err, ErrAccountExists) {
			t.Errorf("ret %d = %v, want ErrAccountExists", ret, err)
		}
	}
}

func TestShareDecodesNumberOrText(t *testing.T) {
	fake := newFakeREST(t)
	replies := []string{
		`{"sharings":[{"SID":12,"TE":"guest_2","EE":1,"IC":"https://example.com/a.png"},{"SID":"13","TE":"g@example.com","EE":true},{"SID":14,"TE":"x","EE":0}]}`,
		`{}`,
	}
	fake.handle("GET /v1/sharings/device/987654", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("v") != "v1" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		fmt.Fprint(w, replies[0])
		replies = replies[1:]
	})
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	camera := Device{DeviceID: "987654", WebEndpoint: fake.server.URL}
	shares, err := client.Shares(context.Background(), camera)
	want := []Share{{"12", "guest_2", true}, {"13", "g@example.com", true}, {"14", "x", false}}
	if err != nil || !slices.Equal(shares, want) {
		t.Fatalf("Shares = %+v, %v, want %+v", shares, err, want)
	}
	if shares, err := client.Shares(context.Background(), camera); err != nil || shares == nil || len(shares) != 0 {
		t.Fatalf("no share: %#v, %v", shares, err)
	}
}

// TestShareRequestsMatchTheApp: the device ID is a JSON number, the share's
// removal sends {} and leaving sends nothing, all on the camera's web host.
func TestShareRequestsMatchTheApp(t *testing.T) {
	fake := newFakeREST(t)
	var got []string
	record := func(reply string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			got = append(got, r.Method+" "+r.URL.RequestURI()+" "+string(data))
			fmt.Fprint(w, reply)
		}
	}
	fake.handle("POST /v1/sharings", record(`{"sharingid":4321}`))
	fake.handle("PUT /v1/sharing/4321", record(""))
	fake.handle("DELETE /v1/sharing/4321", record(""))
	fake.handle("DELETE /v1/device/987654", record(""))
	client := NewClient(testAccount(), fake.endpoints(), fake.server.Client())
	camera := Device{DeviceID: "987654", WebEndpoint: fake.server.URL}
	ctx := context.Background()
	share, err := client.Share(ctx, camera, "guest@example.com")
	if err != nil || share != (Share{ID: "4321", User: "guest@example.com", Enabled: true}) {
		t.Fatalf("Share = %+v, %v", share, err)
	}
	if err := client.SetShareEnabled(ctx, camera, share.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := client.StopShare(ctx, camera, share.ID); err != nil {
		t.Fatal(err)
	}
	if err := client.LeaveShare(ctx, camera); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`POST /v1/sharings {"deviceid":987654,"username":"guest@example.com"}`,
		`PUT /v1/sharing/4321 {"enable":false}`,
		`DELETE /v1/sharing/4321 {}`,
		`DELETE /v1/device/987654?type=shared `,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("requests:\n%q\nwant\n%q", got, want)
	}
}

// TestResetPasswordRequestMatchesTheApp: unsigned, the user name alone (APK,
// Real).
func TestResetPasswordRequestMatchesTheApp(t *testing.T) {
	fake := newFakeREST(t)
	fake.mux.HandleFunc("POST /v1/user/passreset", func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		if string(data) != `{"username":"someone@example.com"}` {
			t.Errorf("body %s", data)
		}
		if r.Header.Get("x-nvs-signature") != "" || r.Header.Get("x-nvs-ucid") != AppUCID {
			t.Error("signed, or without the app's client id")
		}
		w.WriteHeader(http.StatusNoContent)
	})
	if err := NewClient(testAccount(), fake.endpoints(), fake.server.Client()).ResetPassword(context.Background()); err != nil {
		t.Fatal(err)
	}
}
