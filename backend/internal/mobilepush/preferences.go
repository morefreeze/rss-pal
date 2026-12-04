package mobilepush

import (
	"errors"
	"time"
)

type Preferences struct {
	Frequency         string `json:"frequency"`
	QuietHoursEnabled bool   `json:"quiet_hours_enabled"`
	QuietStartHour    int    `json:"quiet_start_hour"`
	QuietEndHour      int    `json:"quiet_end_hour"`
}

func DefaultPreferences() Preferences {
	return Preferences{Frequency: "daily_2", QuietHoursEnabled: true, QuietStartHour: 22, QuietEndHour: 8}
}

var ErrInvalidPreferences = errors.New("invalid push preferences or quiet hours cover every digest window")

func (p Preferences) hours() []int {
	switch p.Frequency {
	case "daily_1":
		return []int{9}
	case "daily_2":
		return []int{9, 20}
	case "every_3h":
		return []int{0, 3, 6, 9, 12, 15, 18, 21}
	default:
		return nil
	}
}

func (p Preferences) quiet(hour int) bool {
	if !p.QuietHoursEnabled || p.QuietStartHour == p.QuietEndHour {
		return false
	}
	if p.QuietStartHour < p.QuietEndHour {
		return hour >= p.QuietStartHour && hour < p.QuietEndHour
	}
	return hour >= p.QuietStartHour || hour < p.QuietEndHour
}

func (p Preferences) Validate() error {
	if p.QuietStartHour < 0 || p.QuietStartHour > 23 || p.QuietEndHour < 0 || p.QuietEndHour > 23 {
		return ErrInvalidPreferences
	}
	for _, hour := range p.hours() {
		if !p.quiet(hour) {
			return nil
		}
	}
	return ErrInvalidPreferences
}

// nextDigestWindow is strictly after now. Invalid/all-silent preferences have
// no window; callers validate writes and the worker safely skips legacy rows.
func nextDigestWindow(now time.Time, p Preferences) time.Time {
	if p.Validate() != nil {
		return time.Time{}
	}
	local := now.In(beijingTime)
	for day := 0; day < 2; day++ {
		for _, hour := range p.hours() {
			candidate := time.Date(local.Year(), local.Month(), local.Day()+day, hour, 0, 0, 0, beijingTime)
			if candidate.After(now) && !p.quiet(hour) {
				return candidate
			}
		}
	}
	return time.Time{}
}

func eligibleWindow(at time.Time, p Preferences) bool {
	return nextDigestWindow(at.Add(-time.Nanosecond), p).Equal(at)
}
