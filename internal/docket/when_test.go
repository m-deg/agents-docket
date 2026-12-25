package docket

import (
	"testing"
	"time"
)

// Wednesday, December 30, 2026, 10:20 in a zone with daylight saving time.
func testNow(t *testing.T) time.Time {
	t.Helper()
	zone, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Skipf("no time zone data: %v", err)
	}
	return time.Date(2026, 12, 30, 10, 20, 0, 0, zone)
}

const testLayout = "2006-01-02 15:04"

func TestParseWhen(t *testing.T) {
	now := testNow(t)
	for text, want := range map[string]string{
		"45m":              "2026-12-30 11:05",
		"3h":               "2026-12-30 13:20",
		"2d":               "2027-01-01 10:20",
		"1w":               "2027-01-06 10:20",
		"14:30":            "2026-12-30 14:30",
		"9:05":             "2026-12-31 09:05", // already past today
		"tomorrow":         "2026-12-31 09:00",
		"Tomorrow  16:45":  "2026-12-31 16:45",
		"fri 16:00":        "2027-01-01 16:00",
		"wednesday 11:00":  "2026-12-30 11:00",
		"wed":              "2027-01-06 09:00", // 09:00 today is past
		"2027-01-05 08:30": "2027-01-05 08:30",
		"2027-01-05":       "2027-01-05 09:00",
	} {
		got, err := ParseWhen(text, now)
		if err != nil || got.Format(testLayout) != want {
			t.Errorf("ParseWhen(%q) = %s, %v; want %s", text, got.Format(testLayout), err, want)
		}
	}
	for _, text := range []string{
		"", "0m", "soon", "25:00", "14:60", "fri 9am", "2026-12-29", "2026-02-30", "2028-06-01", "9999d", "-3h", "tomorrow 09:00 x",
	} {
		if got, err := ParseWhen(text, now); err == nil {
			t.Errorf("ParseWhen(%q) = %s, want an error", text, got)
		}
	}
}

// A day is a calendar day: the clock time stays the same when the clocks change.
func TestParseWhenKeepsTheClockAcrossDaylightSaving(t *testing.T) {
	now := time.Date(2027, 3, 13, 10, 0, 0, 0, testNow(t).Location())
	got, err := ParseWhen("1d", now)
	if err != nil || got.Format(testLayout) != "2027-03-14 10:00" || got.Sub(now) != 23*time.Hour {
		t.Fatalf("got %s after %s, %v", got, got.Sub(now), err)
	}
}

func TestScheduleNext(t *testing.T) {
	now := testNow(t) // a Wednesday
	for text, want := range map[string]string{
		"every 30m":     "2026-12-30 10:50",
		"every 2d":      "2027-01-01 10:20",
		"daily 09:00":   "2026-12-31 09:00",
		"daily 11:00":   "2026-12-30 11:00",
		"Weekdays":      "2026-12-31 09:00",
		"weekends 8:15": "2027-01-02 08:15",
		"mon,thu 14:30": "2026-12-31 14:30",
		"wed 10:20":     "2027-01-06 10:20", // exactly now counts as past
	} {
		schedule, err := ParseSchedule(text)
		if err != nil {
			t.Errorf("ParseSchedule(%q): %v", text, err)
			continue
		}
		if got := schedule.Next(now).Format(testLayout); got != want {
			t.Errorf("%q runs next at %s, want %s", text, got, want)
		}
	}
	for _, text := range []string{"", "every", "every 4m", "every 400d", "hourly", "mon;tue 09:00", "mon, 09:00", "daily 24:00"} {
		if _, err := ParseSchedule(text); err == nil {
			t.Errorf("ParseSchedule(%q) succeeded, want an error", text)
		}
	}
}
