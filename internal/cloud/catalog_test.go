package cloud

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"testing"
)

func setting(t *testing.T, key string) Setting {
	t.Helper()
	for _, candidate := range Settings {
		if candidate.Key == key {
			return candidate
		}
	}
	t.Fatalf("no setting %q", key)
	return Setting{}
}

// apiValue is a value as it arrives in an API request body.
func apiValue(t *testing.T, text string) any {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

// jsonState is a camera state with its maps decoded from JSON, as read.
func jsonState(t *testing.T, reported, desired, alerts string) State {
	t.Helper()
	state := State{}
	for _, part := range []struct {
		text   string
		target *map[string]any
	}{{reported, &state.Reported}, {desired, &state.Desired}, {alerts, &state.Alerts}} {
		if part.text != "" {
			if err := json.Unmarshal([]byte(part.text), part.target); err != nil {
				t.Fatal(err)
			}
		}
	}
	return state
}

func patchJSON(t *testing.T, s Setting, value string, state State) string {
	t.Helper()
	patch, err := s.Patch(apiValue(t, value), state)
	if err != nil {
		t.Fatalf("%s.Patch(%s): %v", s.Key, value, err)
	}
	data, _ := json.Marshal(patch)
	return string(data)
}

func TestSettingKeysUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range Settings {
		if seen[s.Key] {
			t.Errorf("duplicate key %q", s.Key)
		}
		seen[s.Key] = true
	}
}

func TestValuePrefersDesired(t *testing.T) {
	state := jsonState(t, `{"flip":false,"motion":{"on":true,"sensitivity":40},"sleep":true}`,
		`{"flip":true,"motion":{"sensitivity":70},"sleep":false}`, "")
	for key, want := range map[string]any{
		"flip": true, "motion_sensitivity": 70, "motion_detection": true,
		// Set by command, read from reported only (APK).
		"sleep": true,
	} {
		if got, ok := setting(t, key).Value(state); !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %v (%v), want %v", key, got, ok, want)
		}
	}
	if _, ok := setting(t, "status_light").Value(state); ok {
		t.Error("an absent key has a value")
	}
}

func TestSelectReadsCloudValues(t *testing.T) {
	state := jsonState(t, `{"nightVisionMode":2,"lightTimer":{"pirTriggerType":1,"pir":60}}`, "",
		`{"motion":{"cooldownInS":600}}`)
	for key, want := range map[string]any{
		"night_vision": "never", "floodlight_trigger": "day_and_night", "floodlight_motion_duration": "60",
		"alert_pause": "600",
	} {
		if got, ok := setting(t, key).Value(state); !ok || got != want {
			t.Errorf("%s = %v (%v), want %v", key, got, ok, want)
		}
	}
	// A value the app does not offer reads as unknown, not as a wrong option.
	if _, ok := setting(t, "night_vision").Value(jsonState(t, `{"nightVisionMode":9}`, "", "")); ok {
		t.Error("unknown night vision mode read as an option")
	}
}

func TestPatchShadowOnlyItsKey(t *testing.T) {
	state := jsonState(t, `{"motion":{"on":true,"sensitivity":40}}`, "", "")
	for _, test := range []struct{ key, value, want string }{
		{"flip", `true`, `{"flip":true}`},
		{"speaker_volume", `35`, `{"speakerVolume":35}`},
		{"night_vision", `"always"`, `{"nightVisionMode":1}`},
		{"motion_sensitivity", `70`, `{"motion":{"sensitivity":70}}`},
		{"motion_zones", `[1,2,3,4]`, `{"motion":{"zone2":15}}`},
		{"motion_schedule", `[{"days":["mon"],"start":"08:30","end":"18:00"}]`, `{"motion":{"time2":"02579105"}}`},
		// No slot: all day, every day.
		{"motion_schedule", `[]`, `{"motion":{"time2":"001001ff"}}`},
		{"sleep_schedule", `{"days":["sat","sun"],"start":"22:15","end":"07:45"}`, `{"sleepTimer":"b4f3ed83"}`},
		{"sleep_schedule", `null`, `{"sleepTimer":""}`},
		// The app's disabled floodlight schedule.
		{"floodlight_schedule", `null`, `{"lightTimer":{"scheduler":"00100100"}}`},
		{"floodlight_motion_duration", `"120"`, `{"lightTimer":{"pir":120}}`},
		{"codec", `"h265"`, `{"vcodec":1}`},
	} {
		if got := patchJSON(t, setting(t, test.key), test.value, state); got != test.want {
			t.Errorf("%s=%s: patch %s, want %s", test.key, test.value, got, test.want)
		}
	}
}

func TestPatchControl(t *testing.T) {
	for _, test := range []struct{ key, value, want string }{
		{"sleep", `true`, `{"sleep":true}`},
		{"floodlight", `false`, `{"light":false}`},
		{"siren", `true`, `{"buzzer_ring":{"on":true}}`},
	} {
		s := setting(t, test.key)
		if s.Channel != ChannelControl {
			t.Errorf("%s is not sent by command", test.key)
		}
		if got := patchJSON(t, s, test.value, State{}); got != test.want {
			t.Errorf("%s=%s: patch %s, want %s", test.key, test.value, got, test.want)
		}
	}
}

func TestPatchRejectsBadValues(t *testing.T) {
	for _, test := range []struct{ key, value string }{
		{"speaker_volume", `101`}, {"speaker_volume", `-1`}, {"speaker_volume", `10.5`},
		{"speaker_volume", `"35"`}, {"flip", `"true"`}, {"night_vision", `"dark"`},
		{"alert_pause", `"45"`}, {"motion_zones", `[]`}, {"motion_zones", `[13]`},
		{"motion_schedule", `[{"days":[],"start":"08:00","end":"09:00"}]`},
		{"motion_schedule", `"001001ff"`}, {"name", `""`}, {"name", `5`},
	} {
		if _, err := setting(t, test.key).Patch(apiValue(t, test.value), State{}); err == nil {
			t.Errorf("%s=%s accepted", test.key, test.value)
		}
	}
}

func TestAlertFilters(t *testing.T) {
	alerts := `{"push":{"motion":{"enable":true,"useFilter":true,"filters":["person"]},"doorbell":{"enable":false}}}`
	state := jsonState(t, "", "", alerts)
	for key, want := range map[string]any{
		"motion_notifications": true, "doorbell_notifications": false,
		"alert_all_motion": false, "alert_person": true, "alert_vehicle": false,
	} {
		if got, ok := setting(t, key).Value(state); !ok || got != want {
			t.Errorf("%s = %v (%v), want %v", key, got, ok, want)
		}
	}
	// The app sends the whole selection with useFilter (APK).
	for _, test := range []struct{ key, value, want string }{
		{"alert_vehicle", `true`, `{"push":{"motion":{"filters":["person","vehicle"],"useFilter":true}}}`},
		{"alert_all_motion", `true`, `{"push":{"motion":{"filters":["person"],"useFilter":false}}}`},
		{"motion_notifications", `false`, `{"push":{"motion":{"enable":false}}}`},
		{"doorbell_notifications", `true`, `{"push":{"doorbell":{"enable":true}}}`},
		{"alert_pause", `"1800"`, `{"motion":{"cooldownInS":1800}}`},
	} {
		if got := patchJSON(t, setting(t, test.key), test.value, state); got != test.want {
			t.Errorf("%s=%s: patch %s, want %s", test.key, test.value, got, test.want)
		}
	}
	// With useFilter, at least one category stays chosen, as the app requires.
	if _, err := setting(t, "alert_person").Patch(false, state); !errors.Is(err, ErrNoCategory) {
		t.Errorf("the last category removed while filtering: %v", err)
	}
	unfiltered := jsonState(t, "", "", `{"push":{"motion":{"useFilter":false,"filters":[]}}}`)
	if _, err := setting(t, "alert_all_motion").Patch(false, unfiltered); !errors.Is(err, ErrNoCategory) {
		t.Errorf("filtering turned on with no category: %v", err)
	}
}

// ourCameras is the ability of our three cameras (Real).
var ourCameras = Ability{CN: 546849463, CN2: 99548441, VI: 32}

func offered(ability Ability) []string {
	keys := []string{}
	for _, s := range Settings {
		if s.Available(ability) {
			keys = append(keys, s.Key)
		}
	}
	return keys
}

func TestOurCamerasOffer(t *testing.T) {
	want := []string{"flip", "night_vision", "speaker_volume", "startup_tone", "status_light",
		"motion_detection", "motion_sensitivity", "human_detection", "motion_zones", "motion_schedule",
		"sleep", "sleep_schedule", "motion_notifications", "alert_all_motion",
		"alert_other_motion", "alert_person", "alert_pet", "alert_animal", "alert_vehicle", "alert_package",
		"alert_bird", "alert_pause", "time_zone", "name"}
	if got := offered(ourCameras); !reflect.DeepEqual(got, want) {
		t.Errorf("offered %v\nwant    %v", got, want)
	}
	for command, spec := range Commands {
		if !spec.Available(ourCameras) {
			t.Errorf("%s not offered", command)
		}
	}
}

// TestAbilityBits follows the app's bit test of each field (APK): the
// floodlight's fields each have their own, the chime two, the doorbell
// alerts CN2&4.
func TestAbilityBits(t *testing.T) {
	for _, test := range []struct {
		ability Ability
		want    []string
	}{
		{Ability{}, []string{"time_zone", "name"}},
		{Ability{CN: 1024}, []string{"floodlight", "time_zone", "name"}},
		{Ability{CN2: 536870912}, []string{"floodlight_brightness", "time_zone", "name"}},
		{Ability{CN2: 32}, []string{"floodlight_manual_duration", "floodlight_motion_duration", "time_zone", "name"}},
		{Ability{CN2: 64}, []string{"floodlight_manual_duration", "floodlight_motion_duration", "time_zone", "name"}},
		{Ability{CN2: 1 << 31}, []string{"floodlight_motion_duration", "floodlight_trigger", "time_zone", "name"}},
		{Ability{CN2: 33554432}, []string{"floodlight_schedule", "time_zone", "name"}},
		{Ability{CN2: 512}, []string{"chime_type", "chime_duration", "time_zone", "name"}},
		{Ability{CN: 67108864}, []string{"chime_type", "chime_duration", "time_zone", "name"}},
		{Ability{CN2: 4}, []string{"doorbell_notifications", "alert_pause", "time_zone", "name"}},
		// One of the two codec bits is not enough.
		{Ability{CN2: 67108864}, []string{"time_zone", "name"}},
		{Ability{CN2: 67108864 | 134217728}, []string{"codec", "time_zone", "name"}},
		{Ability{CN2: 16}, []string{"time_zone", "name"}},
	} {
		if got := offered(test.ability); !reflect.DeepEqual(got, test.want) {
			t.Errorf("%+v offers %v, want %v", test.ability, got, test.want)
		}
	}
	if Commands[CommandReboot].Available(Ability{CN2: 262144}) ||
		!Commands[CommandReboot].Available(Ability{CN2: 524288}) ||
		Commands[CommandFormatSD].Available(Ability{CN2: 262144}) ||
		!Commands[CommandFormatSD].Available(Ability{CN: 1048576}) {
		t.Error("reboot or SD formatting follows the wrong bit")
	}
}

// TestOwnerOnlyFlags: the app shows a shared account none of the settings
// screens (APK) and the cloud refuses it shadow writes (Real); the sleep
// command works for it (Real), and the app offers it the floodlight (APK).
func TestOwnerOnlyFlags(t *testing.T) {
	for _, s := range Settings {
		if want := s.Key != "sleep" && s.Key != "floodlight"; s.OwnerOnly != want {
			t.Errorf("%s: OwnerOnly %v, want %v", s.Key, s.OwnerOnly, want)
		}
	}
	for command, spec := range Commands {
		if !spec.OwnerOnly {
			t.Errorf("%s is not owner-only", command)
		}
	}
}

func TestCommandTopics(t *testing.T) {
	for command, want := range map[Command]struct {
		topic string
		reply bool
	}{
		CommandReboot: {"reboot", false}, CommandFormatSD: {"extformat", false},
		CommandInstallFirmware: {"sysupgrade", true}, CommandScanWiFi: {"wifilist", true},
		CommandChangeWiFi: {"control", false},
	} {
		if spec := Commands[command]; spec.Topic != want.topic || spec.Reply != want.reply {
			t.Errorf("%s: topic %q reply %v, want %q %v", command, spec.Topic, spec.Reply, want.topic, want.reply)
		}
	}
	if len(Commands) != 5 {
		t.Errorf("%d commands, want 5", len(Commands))
	}
}

// TestTimeZoneEncoding: the app sends the summer offset all year as hhmm,
// and whether the zone has summer time (APK).
func TestTimeZoneEncoding(t *testing.T) {
	for name, want := range map[string]TimeZone{
		"Europe/Paris":     {Name: "Europe/Paris", Offset: 200, SummerTime: true},
		"Asia/Kolkata":     {Name: "Asia/Kolkata", Offset: 530, SummerTime: false},
		"America/St_Johns": {Name: "America/St_Johns", Offset: -230, SummerTime: true},
		"UTC":              {Name: "UTC", Offset: 0, SummerTime: false},
	} {
		patch, err := setting(t, "time_zone").Patch(name, State{})
		if err != nil || patch != want {
			t.Errorf("%s: %+v (%v), want %+v", name, patch, err, want)
		}
	}
	for _, bad := range []any{"", "Mars/Base", 5} {
		if _, err := setting(t, "time_zone").Patch(bad, State{}); err == nil {
			t.Errorf("time zone %v accepted", bad)
		}
	}
}

// TestChime: the app writes the type with its duration: the chosen 1 to
// 10 s for a digital chime, 300 ms for a mechanical one, 0 for none (APK).
func TestChime(t *testing.T) {
	digital := jsonState(t, `{"chime":{"type":0,"shortcutTime":5000}}`, "", "")
	mechanical := jsonState(t, `{"chime":{"type":1,"shortcutTime":300}}`, "", "")
	if got, ok := setting(t, "chime_duration").Value(digital); !ok || got != 5 {
		t.Errorf("digital duration = %v (%v), want 5", got, ok)
	}
	if _, ok := setting(t, "chime_duration").Value(mechanical); ok {
		t.Error("a mechanical chime has a chosen duration")
	}
	for _, test := range []struct {
		key, value string
		state      State
		want       string
	}{
		{"chime_duration", `7`, digital, `{"chime":{"shortcutTime":7000}}`},
		{"chime_type", `"mechanical"`, digital, `{"chime":{"shortcutTime":300,"type":1}}`},
		{"chime_type", `"none"`, digital, `{"chime":{"shortcutTime":0,"type":2}}`},
		{"chime_type", `"digital"`, digital, `{"chime":{"shortcutTime":5000,"type":0}}`},
		// Back to digital with no chosen duration: the shortest.
		{"chime_type", `"digital"`, mechanical, `{"chime":{"shortcutTime":1000,"type":0}}`},
	} {
		if got := patchJSON(t, setting(t, test.key), test.value, test.state); got != test.want {
			t.Errorf("%s=%s: patch %s, want %s", test.key, test.value, got, test.want)
		}
	}
	for _, test := range []struct {
		value string
		state State
	}{{`11`, digital}, {`0`, digital}, {`5`, mechanical}} {
		if _, err := setting(t, "chime_duration").Patch(apiValue(t, test.value), test.state); err == nil {
			t.Errorf("chime duration %s accepted", test.value)
		}
	}
}

// TestSettingsTranslatedInHomeAssistant: the integration makes an entity of
// each setting, named by its key, or shows it on its settings sensor; a key
// without a name there would show the device's name instead.
func TestSettingsTranslatedInHomeAssistant(t *testing.T) {
	raw, err := os.ReadFile("../../custom_components/netvue_bridge/strings.json")
	if err != nil {
		t.Fatal(err)
	}
	var translations struct {
		Entity map[string]map[string]struct {
			Name            string            `json:"name"`
			State           map[string]string `json:"state"`
			StateAttributes map[string]struct {
				Name string `json:"name"`
			} `json:"state_attributes"`
		} `json:"entity"`
	}
	if err := json.Unmarshal(raw, &translations); err != nil {
		t.Fatal(err)
	}
	for _, setting := range Settings {
		if setting.Kind == KindValue {
			if translations.Entity["sensor"]["cloud_settings"].StateAttributes[setting.Key].Name == "" {
				t.Errorf("%s: no name on the cloud_settings sensor", setting.Key)
			}
			continue
		}
		entity := translations.Entity[string(setting.Kind)][setting.Key]
		if entity.Name == "" {
			t.Errorf("%s: no %s name", setting.Key, setting.Kind)
		}
		for _, option := range setting.Options {
			if entity.State[option] == "" {
				t.Errorf("%s: no label for option %s", setting.Key, option)
			}
		}
	}
}

// The app offers installing with a newer version (last four characters,
// compared as text) and formatting with a card not being formatted (APK).
func TestCommandOfferedAsTheApp(t *testing.T) {
	device := func(newest string) Device {
		return Device{Ability: ourCameras, CurrentFirmware: "4203411735", NewestFirmware: newest}
	}
	state := func(reported map[string]any) State { return State{Reported: reported} }
	installed := map[string]any{"romVersion": "4203411735"}
	for _, test := range []struct {
		name     string
		command  Command
		device   Device
		reported map[string]any
		want     bool
	}{
		{"newer version", CommandInstallFirmware, device("4203419999"), installed, true},
		{"same version", CommandInstallFirmware, device("4203411735"), installed, false},
		{"older version", CommandInstallFirmware, device("4203410000"), installed, false},
		{"no newest", CommandInstallFirmware, device(""), installed, false},
		{"installed from the device", CommandInstallFirmware, device("4203419999"), map[string]any{}, true},
		{"card in", CommandFormatSD, device(""), map[string]any{"extStorage": map[string]any{"status": 1.0}}, true},
		{"card full", CommandFormatSD, device(""), map[string]any{"extStorage": map[string]any{"status": 5.0}}, true},
		{"formatting", CommandFormatSD, device(""), map[string]any{"extStorage": map[string]any{"status": 3.0}}, false},
		{"no card", CommandFormatSD, device(""), map[string]any{}, false},
		{"reboot", CommandReboot, device(""), map[string]any{}, true},
		{"unknown", Command("self_destruct"), device(""), map[string]any{}, false},
	} {
		if got := test.command.Offered(test.device, state(test.reported)); got != test.want {
			t.Errorf("%s: offered %v, want %v", test.name, got, test.want)
		}
	}
}
