package cloud

import (
	"reflect"
	"testing"
)

var everyDay = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

func TestEncodeSlotVectors(t *testing.T) {
	for _, test := range []struct {
		slot Slot
		want string
	}{
		// Real motion.time2 of our cameras: every day, all day.
		{Slot{Days: everyDay, Start: "00:00", End: "00:00"}, "001001ff"},
		{Slot{Days: []string{"mon", "tue", "wed", "thu", "fri"}, Start: "08:30", End: "18:00"}, "0257917d"},
		{Slot{Days: []string{"sat", "sun"}, Start: "22:15", End: "07:45"}, "b4f3ed83"},
	} {
		got, err := EncodeSlot(test.slot)
		if err != nil || got != test.want {
			t.Errorf("EncodeSlot(%+v) = %q, %v; want %q", test.slot, got, err, test.want)
		}
	}
}

func TestEncodeSlotRejects(t *testing.T) {
	for _, slot := range []Slot{
		{Days: nil, Start: "08:00", End: "09:00"},
		{Days: []string{"monday"}, Start: "08:00", End: "09:00"},
		{Days: everyDay, Start: "24:00", End: "09:00"},
		{Days: everyDay, Start: "08:60", End: "09:00"},
		{Days: everyDay, Start: "8h", End: "09:00"},
	} {
		if _, err := EncodeSlot(slot); err == nil {
			t.Errorf("EncodeSlot(%+v) accepted", slot)
		}
	}
}

func TestDecodeScheduleRoundTrip(t *testing.T) {
	slots := []Slot{
		{Days: everyDay, Start: "00:00", End: "00:00"},
		{Days: []string{"mon", "tue", "wed", "thu", "fri"}, Start: "08:30", End: "18:00"},
		{Days: []string{"sun", "sat"}, Start: "22:15", End: "07:45"},
		{Days: []string{"wed"}, Start: "12:00", End: "13:05"},
		{Days: []string{"sun"}, Start: "23:59", End: "00:01"},
	}
	encoded, err := EncodeSchedule(slots)
	if err != nil || len(encoded) != 40 {
		t.Fatalf("EncodeSchedule = %q, %v", encoded, err)
	}
	decoded, err := DecodeSchedule(encoded)
	if err != nil || !reflect.DeepEqual(decoded, slots) {
		t.Fatalf("DecodeSchedule = %+v, %v; want %+v", decoded, err, slots)
	}
	if _, err := EncodeSchedule(append(slots, slots[0])); err == nil {
		t.Error("six slots accepted")
	}
}

func TestDecodeScheduleSkipsInactive(t *testing.T) {
	// The app's disabled floodlight schedule: inactive, 00:00 to 00:00.
	slots, err := DecodeSchedule("00100100")
	if err != nil || len(slots) != 0 {
		t.Fatalf("DecodeSchedule = %+v, %v; want none", slots, err)
	}
	if slots, err := DecodeSchedule(""); err != nil || len(slots) != 0 {
		t.Fatalf("DecodeSchedule(\"\") = %+v, %v", slots, err)
	}
	for _, bad := range []string{"001001f", "zz1001ff"} {
		if _, err := DecodeSchedule(bad); err == nil {
			t.Errorf("DecodeSchedule(%q) accepted", bad)
		}
	}
}

func TestZonesRoundTrip(t *testing.T) {
	all := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	for _, test := range []struct {
		cells []int
		mask  int
	}{{all, 4095}, {[]int{1}, 1}, {[]int{12}, 2048}, {[]int{1, 5, 9}, 273}} {
		mask, err := EncodeZones(test.cells)
		if err != nil || mask != test.mask {
			t.Errorf("EncodeZones(%v) = %d, %v; want %d", test.cells, mask, err, test.mask)
		}
		if cells := DecodeZones(test.mask); !reflect.DeepEqual(cells, test.cells) {
			t.Errorf("DecodeZones(%d) = %v, want %v", test.mask, cells, test.cells)
		}
	}
	for _, bad := range [][]int{nil, {0}, {13}} {
		if _, err := EncodeZones(bad); err == nil {
			t.Errorf("EncodeZones(%v) accepted", bad)
		}
	}
}
