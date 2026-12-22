package cloud

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Kind is how a setting is shown and changed: Home Assistant's entity types,
// and a structured value set by an action.
type Kind string

const (
	KindSwitch Kind = "switch"
	KindNumber Kind = "number"
	KindSelect Kind = "select"
	KindText   Kind = "text"
	KindValue  Kind = "value"
)

// Channel is where a setting is read and written.
type Channel int

const (
	// ChannelShadow: the shadow's desired document; only the owner writes it (Real).
	ChannelShadow Channel = iota
	// ChannelAlerts: the REST alert settings.
	ChannelAlerts
	ChannelTimeZone
	ChannelName
	// ChannelControl: the MQTT control command; the state comes back in reported.
	ChannelControl
)

// State is what was last read of a camera.
type State struct {
	Reported, Desired, Alerts map[string]any
	TimeZone                  *TimeZone
	Name                      string
}

// Setting is a camera setting of the Netvue app, under the bridge's API key.
type Setting struct {
	Key  string
	Kind Kind
	// Min and Max bound a number.
	Min, Max int
	// Options are a select's API values.
	Options []string
	// OwnerOnly: a shared account may not change it.
	OwnerOnly bool
	// ReadOnly: shown, never written, until a real camera proves its encoding.
	ReadOnly bool
	Channel  Channel
	// Path is the dotted key in the shadow, the alert settings or the
	// control payload.
	Path    string
	offered func(Ability) bool
	// values are the cloud values of Options, in order.
	values []any
	// decode reads the cloud value; encode checks the API value and gives the
	// cloud's. patch replaces both for alert filters, which send more than their key.
	decode func(any) (any, bool)
	encode func(any) (any, error)
	patch  func(any, State) (map[string]any, error)
}

func cn(mask uint64) func(Ability) bool  { return func(a Ability) bool { return a.CN&mask == mask } }
func cn2(mask uint64) func(Ability) bool { return func(a Ability) bool { return a.CN2&mask == mask } }
func vi(mask uint64) func(Ability) bool  { return func(a Ability) bool { return a.VI&mask == mask } }

func either(tests ...func(Ability) bool) func(Ability) bool {
	return func(a Ability) bool {
		return slices.ContainsFunc(tests, func(test func(Ability) bool) bool { return test(a) })
	}
}

var (
	// floodlightTimer: the app's light timer screen, which shows both durations (APK).
	floodlightTimer = either(cn2(32), cn2(64))
	chimeBits       = either(cn2(512), cn(67108864))
	motionAlerts    = cn(16384)
)

// alertCategories are the app's notification filters (APK); only motion has them.
var alertCategories = []string{"other_motion", "person", "pet", "animal", "vehicle", "package", "bird"}

// Settings are every camera setting of the Netvue app's camera screens
// (docs/netvue-cloud.md), offered by the app's ability bit tests.
var Settings = func() []Setting {
	settings := []Setting{
		boolean("flip", ChannelShadow, "flip", vi(32)),
		boolean("distortion_correction", ChannelShadow, "ldc", vi(128)),
		choice("night_vision", ChannelShadow, "nightVisionMode", cn2(8192),
			[]string{"auto", "always", "never"}, []any{0, 1, 2}),
		// Both bits: H.264 and H.265 offered.
		choice("codec", ChannelShadow, "vcodec", cn2(67108864|134217728), []string{"h264", "h265"}, []any{0, 1}),
		number("speaker_volume", ChannelShadow, "speakerVolume", cn2(1024), 0, 100),
		boolean("startup_tone", ChannelShadow, "startUpTone", cn2(16384)),
		boolean("status_light", ChannelShadow, "statusLight", cn2(32768)),
		boolean("motion_detection", ChannelShadow, "motion.on", cn(16384)),
		number("motion_sensitivity", ChannelShadow, "motion.sensitivity", cn2(8), 0, 100),
		// The app also tests a build flag, true in 5.27.0 (APK).
		boolean("human_detection", ChannelShadow, "motion.bd", cn2(4194304)),
		zones("motion_zones", "motion.zone2", cn2(16|4096)),
		schedule("motion_schedule", "motion.time2", cn2(4096)),
		boolean("sound_detection", ChannelShadow, "soundDetect.on", vi(256)),
		number("sound_sensitivity", ChannelShadow, "soundDetect.sensitivity", vi(256), 0, 100),
		boolean("floodlight", ChannelControl, "light", cn(1024)),
		number("floodlight_brightness", ChannelShadow, "lightBrightness", cn2(536870912), 0, 100),
		seconds("floodlight_manual_duration", ChannelShadow, "lightTimer.manual", floodlightTimer,
			30, 60, 300, 600, 1200, 1800, 3600, 7200),
		seconds("floodlight_motion_duration", ChannelShadow, "lightTimer.pir", either(floodlightTimer, cn2(1<<31)),
			10, 20, 30, 60, 120, 300, 600, 900, 1200),
		choice("floodlight_trigger", ChannelShadow, "lightTimer.pirTriggerType", cn2(1<<31),
			[]string{"off", "day_and_night", "night"}, []any{0, 1, 2}),
		slot("floodlight_schedule", "lightTimer.scheduler", cn2(33554432), "00100100"),
		chimeType(),
		chimeDuration(),
		boolean("netvue_x", ChannelShadow, "smartGuard", cn2(128)),
		siren(),
		boolean("sleep", ChannelControl, "sleep", cn2(2048)),
		slot("sleep_schedule", "sleepTimer", cn2(2048), ""),
		boolean("motion_notifications", ChannelAlerts, "push.motion.enable", motionAlerts),
		boolean("doorbell_notifications", ChannelAlerts, "push.doorbell.enable", cn2(4)),
		allMotion(),
	}
	for _, category := range alertCategories {
		settings = append(settings, alertCategory(category))
	}
	settings = append(settings,
		seconds("alert_pause", ChannelAlerts, "motion.cooldownInS", either(motionAlerts, cn2(4)),
			0, 60, 120, 180, 300, 600, 1800, 3600),
		// Read-only: a real camera holds 100/false where the APK formula gives
		// 200/true (netvue-cloud.md, Unknowns).
		Setting{Key: "time_zone", Kind: KindText, Channel: ChannelTimeZone, ReadOnly: true, encode: encodeTimeZone},
		Setting{Key: "name", Kind: KindText, Channel: ChannelName, encode: encodeName},
	)
	// The app shows a shared account none of its settings screens (APK) and
	// the cloud refuses it shadow writes (Real); the sleep command works for
	// it (Real), and the app's player offers it the floodlight (APK).
	for index := range settings {
		settings[index].OwnerOnly = settings[index].Key != "sleep" && settings[index].Key != "floodlight"
	}
	return settings
}()

func boolean(key string, channel Channel, path string, offered func(Ability) bool) Setting {
	return Setting{Key: key, Kind: KindSwitch, Channel: channel, Path: path, offered: offered,
		decode: func(raw any) (any, bool) { value, ok := raw.(bool); return value, ok },
		encode: func(value any) (any, error) {
			if flag, ok := value.(bool); ok {
				return flag, nil
			}
			return nil, errors.New("want true or false")
		}}
}

func number(key string, channel Channel, path string, offered func(Ability) bool, low, high int) Setting {
	return Setting{Key: key, Kind: KindNumber, Min: low, Max: high, Channel: channel, Path: path, offered: offered,
		decode: func(raw any) (any, bool) { return integer(raw) },
		encode: func(value any) (any, error) {
			if number, ok := integer(value); ok && number >= low && number <= high {
				return number, nil
			}
			return nil, fmt.Errorf("want a whole number from %d to %d", low, high)
		}}
}

func integer(raw any) (int, bool) {
	switch value := raw.(type) {
	case float64:
		if value == math.Trunc(value) && math.Abs(value) < 1<<31 {
			return int(value), true
		}
	case int:
		return value, true
	}
	return 0, false
}

func choice(key string, channel Channel, path string, offered func(Ability) bool, options []string, values []any) Setting {
	return Setting{Key: key, Kind: KindSelect, Options: options, Channel: channel, Path: path, offered: offered,
		values: values,
		decode: func(raw any) (any, bool) {
			for index, value := range values {
				if fmt.Sprint(value) == fmt.Sprint(raw) {
					return options[index], true
				}
			}
			return nil, false
		},
		encode: func(value any) (any, error) {
			if index := slices.Index(options, fmt.Sprint(value)); index >= 0 {
				if _, ok := value.(string); ok {
					return values[index], nil
				}
			}
			return nil, fmt.Errorf("want one of %v", options)
		}}
}

// seconds is a select of durations, as the app offers them.
func seconds(key string, channel Channel, path string, offered func(Ability) bool, durations ...int) Setting {
	options, values := make([]string, len(durations)), make([]any, len(durations))
	for index, duration := range durations {
		options[index], values[index] = strconv.Itoa(duration), duration
	}
	return choice(key, channel, path, offered, options, values)
}

func zones(key, path string, offered func(Ability) bool) Setting {
	return Setting{Key: key, Kind: KindValue, Channel: ChannelShadow, Path: path, offered: offered,
		decode: func(raw any) (any, bool) {
			mask, ok := integer(raw)
			return DecodeZones(mask), ok
		},
		encode: func(value any) (any, error) {
			var cells []int
			if err := remarshal(value, &cells); err != nil {
				return nil, errors.New("want a list of cells from 1 to 12")
			}
			return EncodeZones(cells)
		}}
}

// allDay is the app's default detection schedule: every day, all day.
const allDay = "001001ff"

func schedule(key, path string, offered func(Ability) bool) Setting {
	return Setting{Key: key, Kind: KindValue, Channel: ChannelShadow, Path: path, offered: offered,
		decode: func(raw any) (any, bool) {
			text, _ := raw.(string)
			slots, err := DecodeSchedule(text)
			return slots, err == nil && raw != nil
		},
		encode: func(value any) (any, error) {
			var slots []Slot
			if err := remarshal(value, &slots); err != nil {
				return nil, errors.New("want a list of {days, start, end}")
			}
			if len(slots) == 0 {
				return allDay, nil
			}
			return EncodeSchedule(slots)
		}}
}

// slot is a one-record schedule; null clears it with off, the app's "none".
func slot(key, path string, offered func(Ability) bool, off string) Setting {
	return Setting{Key: key, Kind: KindValue, Channel: ChannelShadow, Path: path, offered: offered,
		decode: func(raw any) (any, bool) {
			text, ok := raw.(string)
			slots, err := DecodeSchedule(text)
			if !ok || err != nil {
				return nil, false
			}
			if len(slots) == 0 {
				return nil, true
			}
			return slots[0], true
		},
		encode: func(value any) (any, error) {
			if value == nil {
				return off, nil
			}
			var one Slot
			if err := remarshal(value, &one); err != nil {
				return nil, errors.New("want {days, start, end} or null")
			}
			return EncodeSlot(one)
		}}
}

// chimeDuration is a digital chime's ring, 1 to 10 s, which the app writes in ms (APK).
func chimeDuration() Setting {
	setting := number("chime_duration", ChannelShadow, "chime.shortcutTime", chimeBits, 1, 10)
	setting.decode = func(raw any) (any, bool) {
		ms, ok := integer(raw)
		return ms / 1000, ok && ms%1000 == 0 && ms >= 1000 && ms <= 10000
	}
	encode := setting.encode
	setting.patch = func(value any, state State) (map[string]any, error) {
		if kind, ok := integer(shadowValue(state, "chime.type")); !ok || kind != 0 {
			return nil, errors.New("only a digital chime has a duration")
		}
		duration, err := encode(value)
		if err != nil {
			return nil, err
		}
		return map[string]any{"chime": map[string]any{"shortcutTime": duration.(int) * 1000}}, nil
	}
	return setting
}

// chimeType writes the type with the duration the app gives it: 300 ms for
// a mechanical chime, 0 for none, and for a digital one the chosen
// duration, else the shortest (APK).
func chimeType() Setting {
	setting := choice("chime_type", ChannelShadow, "chime.type", chimeBits,
		[]string{"digital", "mechanical", "none"}, []any{0, 1, 2})
	encode, current := setting.encode, chimeDuration()
	setting.patch = func(value any, state State) (map[string]any, error) {
		kind, err := encode(value)
		if err != nil {
			return nil, err
		}
		duration := 0
		switch kind {
		case 0:
			duration = 1000
			if seconds, ok := current.Value(state); ok {
				duration = seconds.(int) * 1000
			}
		case 1:
			duration = 300
		}
		return map[string]any{"chime": map[string]any{"type": kind, "shortcutTime": duration}}, nil
	}
	return setting
}

// siren is started and stopped by command (APK); reported.buzzer_ring is its state.
func siren() Setting {
	setting := boolean("siren", ChannelControl, "buzzer_ring", cn2(1073741824))
	setting.encode = func(value any) (any, error) {
		if on, ok := value.(bool); ok {
			return map[string]any{"on": on}, nil
		}
		return nil, errors.New("want true or false")
	}
	return setting
}

// motionFilter is the alert settings' push.motion group.
func motionFilter(state State) (bool, []string) {
	group, _ := lookup(state.Alerts, "push.motion").(map[string]any)
	useFilter, _ := group["useFilter"].(bool)
	filters := []string{}
	list, _ := group["filters"].([]any)
	for _, item := range list {
		if text, ok := item.(string); ok {
			filters = append(filters, text)
		}
	}
	return useFilter, filters
}

// ErrNoCategory refuses filtering with no category chosen, as the app does.
var ErrNoCategory = errors.New("choose a notification category first")

// filterPatch is what the app sends from its filter screen: useFilter and the
// whole selection (APK). Filtering needs a category, as in the app.
func filterPatch(useFilter bool, filters []string) (map[string]any, error) {
	if useFilter && len(filters) == 0 {
		return nil, ErrNoCategory
	}
	return map[string]any{"push": map[string]any{"motion": map[string]any{
		"useFilter": useFilter, "filters": filters}}}, nil
}

// allMotion is the app's "All motions": no filter.
func allMotion() Setting {
	setting := boolean("alert_all_motion", ChannelAlerts, "push.motion.useFilter", motionAlerts)
	setting.decode = func(raw any) (any, bool) { useFilter, ok := raw.(bool); return !useFilter, ok }
	setting.patch = func(value any, state State) (map[string]any, error) {
		all, ok := value.(bool)
		if !ok {
			return nil, errors.New("want true or false")
		}
		_, filters := motionFilter(state)
		return filterPatch(!all, filters)
	}
	return setting
}

// alertCategory notifies motion of one category while filtering. The
// categories but other_motion need Netvue's AI subscription (APK).
func alertCategory(category string) Setting {
	setting := boolean("alert_"+category, ChannelAlerts, "push.motion.filters", motionAlerts)
	setting.decode = func(raw any) (any, bool) {
		list, ok := raw.([]any)
		return ok && slices.Contains(list, any(category)), ok
	}
	setting.patch = func(value any, state State) (map[string]any, error) {
		on, ok := value.(bool)
		if !ok {
			return nil, errors.New("want true or false")
		}
		useFilter, filters := motionFilter(state)
		filters = slices.DeleteFunc(filters, func(item string) bool { return item == category })
		if on {
			filters = append(filters, category)
		}
		return filterPatch(useFilter, filters)
	}
	return setting
}

// encodeTimeZone takes an IANA name and gives the app's fields: the summer
// offset all year as hhmm (Paris 200) and whether the zone has summer time (APK).
func encodeTimeZone(value any) (any, error) {
	name, ok := value.(string)
	location, err := time.LoadLocation(name)
	if !ok || name == "" || err != nil {
		return nil, errors.New("want a time zone name such as Europe/Paris")
	}
	year := time.Now().Year()
	_, january := time.Date(year, time.January, 1, 12, 0, 0, 0, location).Zone()
	_, july := time.Date(year, time.July, 1, 12, 0, 0, 0, location).Zone()
	minutes := max(january, july) / 60
	return TimeZone{Name: name, Offset: minutes/60*100 + minutes%60, SummerTime: january != july}, nil
}

// maxName bounds a camera name; the app's limit is unknown.
const maxName = 64

func encodeName(value any) (any, error) {
	name, ok := value.(string)
	name = strings.TrimSpace(name)
	if !ok || name == "" || utf8.RuneCountInString(name) > maxName || !utf8.ValidString(name) ||
		strings.ContainsFunc(name, func(r rune) bool { return r < ' ' }) {
		return nil, fmt.Errorf("want a name of 1 to %d characters", maxName)
	}
	return name, nil
}

// Available: the camera has the setting.
func (s Setting) Available(ability Ability) bool { return s.offered == nil || s.offered(ability) }

// Value is the current value in API form. Like the app, it takes the shadow's
// desired value when there is one; commands' states come from reported.
func (s Setting) Value(state State) (any, bool) {
	var raw any
	switch s.Channel {
	case ChannelShadow:
		raw = shadowValue(state, s.Path)
	case ChannelControl:
		raw = lookup(state.Reported, s.Path)
	case ChannelAlerts:
		raw = lookup(state.Alerts, s.Path)
	case ChannelTimeZone:
		if state.TimeZone == nil {
			return nil, false
		}
		return state.TimeZone.Name, true
	case ChannelName:
		return state.Name, state.Name != ""
	}
	if raw == nil {
		return nil, false
	}
	return s.decode(raw)
}

// Patch is what to send for value: a document holding only this setting
// for the shadow, the alert settings and the control command; a TimeZone; a name.
func (s Setting) Patch(value any, state State) (any, error) {
	if s.patch != nil {
		patch, err := s.patch(value, state)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.Key, err)
		}
		return patch, nil
	}
	encoded, err := s.encode(value)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.Key, err)
	}
	if s.Channel == ChannelTimeZone || s.Channel == ChannelName {
		return encoded, nil
	}
	keys := strings.Split(s.Path, ".")
	patch := map[string]any{keys[len(keys)-1]: encoded}
	for index := len(keys) - 2; index >= 0; index-- {
		patch = map[string]any{keys[index]: patch}
	}
	return patch, nil
}

func shadowValue(state State, path string) any {
	if raw := lookup(state.Desired, path); raw != nil {
		return raw
	}
	return lookup(state.Reported, path)
}

// Command is a one-shot camera command, under the bridge's API key.
type Command string

const (
	CommandReboot          Command = "reboot"
	CommandFormatSD        Command = "format_sd"
	CommandInstallFirmware Command = "install_firmware"
	CommandScanWiFi        Command = "scan_wifi"
	CommandChangeWiFi      Command = "change_wifi"
)

// CommandSpec sends a command on dc/{DSN}/{Topic}, waiting for the camera's
// reply when Reply is set.
type CommandSpec struct {
	Topic     string
	OwnerOnly bool
	Reply     bool
	offered   func(Ability) bool
}

// Available: the camera has the command.
func (c CommandSpec) Available(ability Ability) bool { return c.offered == nil || c.offered(ability) }

// Offered: the camera has the command, and the app would offer it now:
// installing needs a newer version, formatting a card that is not being
// formatted (APK).
func (command Command) Offered(device Device, state State) bool {
	spec, known := Commands[command]
	if !known || !spec.Available(device.Ability) {
		return false
	}
	switch command {
	case CommandInstallFirmware:
		installed, _ := state.Reported["romVersion"].(string)
		return newerFirmware(cmp.Or(installed, device.CurrentFirmware), device.NewestFirmware)
	case CommandFormatSD:
		storage, _ := state.Reported["extStorage"].(map[string]any)
		status, _ := storage["status"].(float64)
		return status == 1 || status == 2 || status == 4 || status == 5
	}
	return true
}

// newerFirmware is the app's test: the newest version's last four characters
// sort after the installed one's, as text (APK).
func newerFirmware(installed, newest string) bool {
	last4 := func(version string) string { return version[max(len(version)-4, 0):] }
	return installed != "" && newest != "" && last4(installed) < last4(newest)
}

// Commands are the app's, which offers them to the owner alone (APK). A
// shared account may list the Wi-Fi networks (Real), but the list only
// serves the change.
var Commands = map[Command]CommandSpec{
	CommandReboot:          {Topic: "reboot", OwnerOnly: true, offered: cn2(524288)},
	CommandFormatSD:        {Topic: "extformat", OwnerOnly: true, offered: cn(1048576)},
	CommandInstallFirmware: {Topic: "sysupgrade", OwnerOnly: true, Reply: true},
	CommandScanWiFi:        {Topic: "wifilist", OwnerOnly: true, Reply: true},
	CommandChangeWiFi:      {Topic: "control", OwnerOnly: true},
}

// lookup follows a dotted path through nested objects; nil when absent.
func lookup(document map[string]any, path string) any {
	var current any = document
	for _, key := range strings.Split(path, ".") {
		object, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current = object[key]
	}
	return current
}

// remarshal converts a decoded JSON value to a typed one.
func remarshal(value any, target any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, target)
}
