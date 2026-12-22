package cloud

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
)

// Slot is one schedule record in readable form. End before start runs past
// midnight; 00:00 to 00:00 is all day.
type Slot struct {
	// Days among sun, mon, tue, wed, thu, fri, sat.
	Days  []string `json:"days"`
	Start string   `json:"start"`
	End   string   `json:"end"`
}

var weekdays = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// maxSlots is what the app offers in motion.time2.
const maxSlots = 5

// EncodeSlot gives the record as the app writes it: 8 hexadecimal digits of a
// 32-bit value. Bit 0 active, 1 to 7 Sunday to Saturday, 8 start set, 9–13
// start hour, 14–19 start minute, 20 end set, 21–25 end hour, 26–31 end minute.
func EncodeSlot(slot Slot) (string, error) {
	if len(slot.Days) == 0 {
		return "", errors.New("a schedule slot needs at least one day")
	}
	value := uint32(1)
	for _, day := range slot.Days {
		index := slices.Index(weekdays, day)
		if index < 0 {
			return "", fmt.Errorf("unknown day %q: want one of %v", day, weekdays)
		}
		value |= 1 << (1 + index)
	}
	startHour, startMinute, err := parseClock(slot.Start)
	if err != nil {
		return "", err
	}
	endHour, endMinute, err := parseClock(slot.End)
	if err != nil {
		return "", err
	}
	value |= 1<<8 | startHour<<9 | startMinute<<14 | 1<<20 | endHour<<21 | endMinute<<26
	return fmt.Sprintf("%08x", value), nil
}

// EncodeSchedule concatenates up to five records.
func EncodeSchedule(slots []Slot) (string, error) {
	if len(slots) > maxSlots {
		return "", fmt.Errorf("at most %d schedule slots", maxSlots)
	}
	encoded := ""
	for _, slot := range slots {
		record, err := EncodeSlot(slot)
		if err != nil {
			return "", err
		}
		encoded += record
	}
	return encoded, nil
}

// DecodeSchedule reads concatenated records; inactive ones are left out.
func DecodeSchedule(encoded string) ([]Slot, error) {
	if len(encoded)%8 != 0 {
		return nil, fmt.Errorf("schedule %q is not made of 8-digit records", encoded)
	}
	slots := []Slot{}
	for start := 0; start < len(encoded); start += 8 {
		parsed, err := strconv.ParseUint(encoded[start:start+8], 16, 32)
		if err != nil {
			return nil, fmt.Errorf("schedule record %q: %w", encoded[start:start+8], err)
		}
		value := uint32(parsed)
		if value&1 == 0 {
			continue
		}
		slot := Slot{Days: []string{}}
		for index, day := range weekdays {
			if value&(1<<(1+index)) != 0 {
				slot.Days = append(slot.Days, day)
			}
		}
		slot.Start = fmt.Sprintf("%02d:%02d", value>>9&31, value>>14&63)
		slot.End = fmt.Sprintf("%02d:%02d", value>>21&31, value>>26&63)
		slots = append(slots, slot)
	}
	return slots, nil
}

func parseClock(text string) (uint32, uint32, error) {
	if len(text) != 5 || text[2] != ':' {
		return 0, 0, fmt.Errorf("time %q: want HH:MM", text)
	}
	hour, errHour := strconv.ParseUint(text[:2], 10, 8)
	minute, errMinute := strconv.ParseUint(text[3:], 10, 8)
	if errHour != nil || errMinute != nil || hour > 23 || minute > 59 {
		return 0, 0, fmt.Errorf("time %q: want HH:MM from 00:00 to 23:59", text)
	}
	return uint32(hour), uint32(minute), nil
}

// zoneCells is the motion.zone2 grid: 4 columns by 3 rows, cell i is bit i-1.
const zoneCells = 12

// EncodeZones gives the motion.zone2 mask of cells 1 to 12.
func EncodeZones(cells []int) (int, error) {
	if len(cells) == 0 {
		return 0, errors.New("at least one detection zone cell is needed")
	}
	mask := 0
	for _, cell := range cells {
		if cell < 1 || cell > zoneCells {
			return 0, fmt.Errorf("zone cell %d: want 1 to %d", cell, zoneCells)
		}
		mask |= 1 << (cell - 1)
	}
	return mask, nil
}

// DecodeZones gives the cells of a motion.zone2 mask, in order.
func DecodeZones(mask int) []int {
	cells := []int{}
	for cell := 1; cell <= zoneCells; cell++ {
		if mask&(1<<(cell-1)) != 0 {
			cells = append(cells, cell)
		}
	}
	return cells
}
