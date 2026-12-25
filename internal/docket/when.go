package docket

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Defaults and limits.
const (
	// defaultHour is the time of day used when only a day is given.
	defaultHour = 9
	// MinInterval is the shortest "every" schedule.
	MinInterval = 5 * time.Minute
	// maxAhead bounds a postponement, so a typo does not hide a session for years.
	maxAhead = 366 * 24 * time.Hour
)

var (
	durationPattern = regexp.MustCompile(`^(\d{1,4})\s*(m|min|h|d|w)$`)
	clockPattern    = regexp.MustCompile(`^([01]?\d|2[0-3]):([0-5]\d)$`)
	datePattern     = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

var weekdayNames = map[string]time.Weekday{
	"sun": time.Sunday, "sunday": time.Sunday,
	"mon": time.Monday, "monday": time.Monday,
	"tue": time.Tuesday, "tuesday": time.Tuesday,
	"wed": time.Wednesday, "wednesday": time.Wednesday,
	"thu": time.Thursday, "thursday": time.Thursday,
	"fri": time.Friday, "friday": time.Friday,
	"sat": time.Saturday, "saturday": time.Saturday,
}

func parseDuration(text string) (time.Duration, bool) {
	match := durationPattern.FindStringSubmatch(text)
	if match == nil {
		return 0, false
	}
	n, err := strconv.Atoi(match[1])
	if err != nil || n == 0 {
		return 0, false
	}
	unit := map[string]time.Duration{
		"m": time.Minute, "min": time.Minute, "h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour,
	}[match[2]]
	return time.Duration(n) * unit, true
}

func parseClock(text string) (hour, minute int, ok bool) {
	match := clockPattern.FindStringSubmatch(text)
	if match == nil {
		return 0, 0, false
	}
	hour, _ = strconv.Atoi(match[1])
	minute, _ = strconv.Atoi(match[2])
	return hour, minute, true
}

func atClock(day time.Time, hour, minute int) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, day.Location())
}

// ParseWhen reads the time a postponed session returns: a delay (45m, 3h, 2d,
// 1w), a time of day (14:30), or a day with an optional time (tomorrow, fri
// 16:00, 2027-01-05 08:30). A day without a time means 09:00. Days and weeks
// keep the clock time across a daylight-saving change.
func ParseWhen(text string, now time.Time) (time.Time, error) {
	text = strings.ToLower(strings.Join(strings.Fields(text), " "))
	when, err := parseWhen(text, now)
	if err != nil {
		return time.Time{}, err
	}
	if !when.After(now) {
		return time.Time{}, fmt.Errorf("%q is in the past", text)
	}
	if when.Sub(now) > maxAhead {
		return time.Time{}, fmt.Errorf("%q is more than a year away", text)
	}
	return when, nil
}

func parseWhen(text string, now time.Time) (time.Time, error) {
	if delay, ok := parseDuration(text); ok {
		if delay%(24*time.Hour) == 0 {
			return now.AddDate(0, 0, int(delay/(24*time.Hour))), nil
		}
		return now.Add(delay), nil
	}
	if hour, minute, ok := parseClock(text); ok {
		when := atClock(now, hour, minute)
		if !when.After(now) {
			when = atClock(now.AddDate(0, 0, 1), hour, minute)
		}
		return when, nil
	}
	unknown := fmt.Errorf("cannot read the time %q; use 45m, 3h, 2d, 1w, 14:30, tomorrow, \"fri 16:00\" or \"2027-01-05 08:30\"", text)
	dayText, clockText, hasClock := strings.Cut(text, " ")
	hour, minute := defaultHour, 0
	if hasClock {
		var ok bool
		if hour, minute, ok = parseClock(clockText); !ok {
			return time.Time{}, unknown
		}
	}
	if dayText == "tomorrow" {
		return atClock(now.AddDate(0, 0, 1), hour, minute), nil
	}
	if weekday, ok := weekdayNames[dayText]; ok {
		when := atClock(now.AddDate(0, 0, (int(weekday)-int(now.Weekday())+7)%7), hour, minute)
		if !when.After(now) {
			when = atClock(when.AddDate(0, 0, 7), hour, minute)
		}
		return when, nil
	}
	if datePattern.MatchString(dayText) {
		day, err := time.ParseInLocation("2006-01-02", dayText, now.Location())
		if err != nil {
			return time.Time{}, unknown
		}
		return atClock(day, hour, minute), nil
	}
	return time.Time{}, unknown
}

// Schedule is when a repeat runs: a fixed interval, or a time of day on some
// weekdays in the host's time zone.
type Schedule struct {
	interval     time.Duration
	hour, minute int
	days         [7]bool
}

// ParseSchedule reads "every 30m", "daily 09:00", "weekdays 09:00",
// "weekends 10:00" or "mon,thu 14:30". The time defaults to 09:00.
func ParseSchedule(text string) (Schedule, error) {
	text = strings.ToLower(strings.Join(strings.Fields(text), " "))
	unknown := fmt.Errorf("cannot read the schedule %q; use \"every 30m\", \"daily 09:00\", \"weekdays 09:00\", \"weekends 10:00\" or \"mon,thu 14:30\"", text)
	if every, ok := strings.CutPrefix(text, "every "); ok {
		interval, ok := parseDuration(every)
		if !ok {
			return Schedule{}, unknown
		}
		if interval < MinInterval || interval > maxAhead {
			return Schedule{}, fmt.Errorf("%q must be between %d minutes and a year", text, int(MinInterval/time.Minute))
		}
		return Schedule{interval: interval}, nil
	}
	daysText, clockText, hasClock := strings.Cut(text, " ")
	schedule := Schedule{hour: defaultHour}
	if hasClock {
		var ok bool
		if schedule.hour, schedule.minute, ok = parseClock(clockText); !ok {
			return Schedule{}, unknown
		}
	}
	for _, name := range strings.Split(daysText, ",") {
		switch name {
		case "daily":
			schedule.days = [7]bool{true, true, true, true, true, true, true}
		case "weekdays":
			for day := time.Monday; day <= time.Friday; day++ {
				schedule.days[day] = true
			}
		case "weekends":
			schedule.days[time.Saturday], schedule.days[time.Sunday] = true, true
		default:
			day, ok := weekdayNames[name]
			if !ok {
				return Schedule{}, unknown
			}
			schedule.days[day] = true
		}
	}
	return schedule, nil
}

// Next is the first run after the given instant. Runs missed while the host
// slept are not replayed one by one, because the caller asks from now.
func (s Schedule) Next(after time.Time) time.Time {
	if s.interval > 0 {
		return after.Add(s.interval)
	}
	for offset := 0; offset <= 7; offset++ {
		when := atClock(after.AddDate(0, 0, offset), s.hour, s.minute)
		if s.days[when.Weekday()] && when.After(after) {
			return when
		}
	}
	// Unreachable: ParseSchedule always sets at least one weekday.
	return after.AddDate(0, 0, 7)
}
