package emulator

import (
	"math"
	"slices"
	"sort"
	"sync"
	"time"
)

// When the phone is used and when it charges. No day is like another: it may charge the
// whole night, or for a while in the morning, or twice in an afternoon, and leave the
// charger before it is full. Nothing of it is kept anywhere: a week begins at four in the
// morning of its first day with the phone full and on the charger, where it has been since
// the evening before, and what comes after is worked out from there, always the same for
// the same phone, seed and week. So any moment can be asked for, in any order.

// stretch is a time in which one thing goes on: the battery is charging, or it is used at
// one pace.
type stretch struct {
	from    time.Time
	level   float64 // when it begins, from 0 to 1
	pace    float64 // what goes out, or in below the knee, of the battery in an hour
	plugged bool
	usb     bool // into a computer, which gives less
}

// At a constant current up to knee, and from there slower and slower.
const (
	knee    = 0.8
	topping = 0.998 // where the charger stops, and it is said to be full
)

// after is how full the battery is some hours into the stretch.
func (s stretch) after(hours float64) float64 {
	if !s.plugged {
		return max(0, s.level-s.pace*hours)
	}
	level := s.level
	if level >= topping {
		return 1
	}
	if level < knee {
		reach := (knee - level) / s.pace
		if hours <= reach {
			return level + s.pace*hours
		}
		level, hours = knee, hours-reach
	}
	if level = 1 - (1-level)*math.Exp(-s.pace*hours/(1-knee)); level >= topping {
		return 1
	}
	return level
}

// flow is what goes in, or out below 0, of the battery in an hour, some hours into it.
func (s stretch) flow(hours float64) float64 {
	if !s.plugged {
		return -s.pace
	}
	switch level := s.after(hours); {
	case level == 1:
		return 0
	case level < knee:
		return s.pace
	default:
		return s.pace * (1 - level) / (1 - knee)
	}
}

const weekStarts = 4 // the hour

// weekOf is the first moment of the week that at is in.
func weekOf(at time.Time) time.Time {
	at = at.Add(-weekStarts * time.Hour)
	day := time.Date(at.Year(), at.Month(), at.Day(), weekStarts, 0, 0, 0, at.Location())
	// Counted from a Thursday, 1970-01-01, so that it begins on a Monday.
	n := (int(time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC).Unix()/86400) + 3) % 7
	return day.AddDate(0, 0, -n)
}

// week works the seven days out.
func (m moment) week(start time.Time) []stretch {
	id := start.Unix() / 3600
	n := int64(0)
	draw := func(from, to float64) float64 {
		n++
		return from + (to-from)*m.draw("habits", id*1000+n)
	}
	chance := func(p float64) bool { return draw(0, 1) < p }
	hours := func(h float64) time.Duration { return time.Duration(h * float64(time.Hour)) }

	// This owner and this phone.
	person := func(what string, from, to float64) float64 { return from + (to-from)*m.draw(what, 0) }
	mains := person("mains", 0.45, 0.85)
	appetite := person("appetite", 0.75, 1.3)

	end := start.AddDate(0, 0, 7)
	var out []stretch
	level, now := 1.0, start
	add := func(s stretch, until time.Time) {
		if until.After(end) {
			until = end
		}
		if !until.After(now) {
			return
		}
		s.from, s.level = now, level
		out = append(out, s)
		level, now = s.after(until.Sub(now).Hours()), until
	}
	charge := func(until time.Time, usb bool) {
		pace := mains
		if usb {
			pace = draw(0.13, 0.22)
		}
		add(stretch{plugged: true, usb: usb, pace: pace}, until)
	}

	wake := func(day time.Time) time.Time {
		if d := day.Weekday(); d == time.Saturday || d == time.Sunday {
			return day.Add(hours(draw(3.2, 6.4))) // from 7h12 to 10h24
		}
		return day.Add(hours(draw(1.6, 4.1))) // from 5h36 to 8h06
	}
	morning := wake(start)
	charge(morning, false)
	for day := range 7 {
		first := start.AddDate(0, 0, day)
		last := first.AddDate(0, 0, 1)
		sleep := first.Add(hours(draw(17.8, 21))) // from 21h48 to 1h00
		if day == 6 {                             // the week ends on the charger
			sleep = first.Add(hours(draw(17.8, 19.3)))
		}
		// What is on for the day: times at which it is plugged in, for so long.
		type plan struct {
			at       time.Time
			for_     time.Duration
			usb, any bool // any: only if it is not nearly full
		}
		var plans []plan
		awake := sleep.Sub(morning).Hours()
		for range 3 {
			if chance(0.36) {
				usb := chance(0.3)
				long := draw(0.3, 1.9)
				if usb {
					long = draw(0.6, 3.5)
				}
				plans = append(plans, plan{at: morning.Add(hours(draw(0.4, awake-0.8))), for_: hours(long), usb: usb})
			}
		}
		allNight := day == 6 || chance(0.62)
		low := draw(0.09, 0.26)  // where its owner looks for a charger
		pace := func() float64 { // of a stretch of the day
			p := draw(0.018, 0.05)
			if chance(0.3) { // a video, a call, a map
				p = draw(0.07, 0.15)
			}
			return p * appetite
		}
		next := func(at time.Time) (p plan, ok bool) {
			for _, x := range plans {
				if !x.at.Before(at) && (!ok || x.at.Before(p.at)) {
					p, ok = x, true
				}
			}
			return p, ok
		}
		for now.Before(sleep) && now.Before(end) {
			charged := out[len(out)-1].plugged
			if charged && sleep.Sub(now) < 40*time.Minute { // it stays where it is for the night
				allNight = true
				break
			}
			if charged { // it has just been taken from there: not to be put back at once
				free := now.Add(40 * time.Minute)
				plans = slices.DeleteFunc(plans, func(p plan) bool { return p.at.Before(free) })
			}
			until := now.Add(hours(draw(0.35, 1.5)))
			if until.After(sleep) {
				until = sleep
			}
			p, planned := next(now)
			if planned && p.at.Before(until) {
				until = p.at
			} else {
				planned = false
			}
			use := stretch{pace: pace()}
			if gone := level - low; use.pace*until.Sub(now).Hours() > gone { // it gets low before that
				add(use, now.Add(hours(max(gone, 0)/use.pace+draw(0.02, 0.25))))
				long, usb := hours(draw(0.5, 2.2)), chance(0.12)
				if sleep.Sub(now) < 20*time.Minute { // and stays there for the night
					allNight = true
					break
				}
				charge(earlier(now.Add(long), sleep), usb)
				continue
			}
			add(use, until)
			if planned && level < 0.93 {
				charge(earlier(now.Add(p.for_), sleep), p.usb)
			} else if planned { // it was not worth it
				add(stretch{pace: pace()}, now.Add(hours(draw(0.1, 0.3))))
			}
		}
		if day == 6 {
			charge(end, false)
			break
		}
		if now.Before(last) { // the night, up to four
			if allNight || level < 0.24 {
				charge(last, false)
			} else {
				add(stretch{pace: draw(0.004, 0.011)}, last)
			}
		}
		morning = wake(last)
		if s := out[len(out)-1]; s.plugged {
			charge(morning, s.usb)
		} else {
			add(stretch{pace: draw(0.004, 0.011)}, morning)
		}
	}
	return out
}

func earlier(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// weeks has those worked out last. It only saves time: any of them would come out the same.
var weeks struct {
	sync.Mutex
	of [4]struct {
		seed  uint64
		start time.Time
		days  []stretch
	}
	next int
}

// now is the stretch that the moment is in, and how many hours into it.
func (m moment) now() (stretch, float64) {
	start := weekOf(m.at)
	weeks.Lock()
	defer weeks.Unlock()
	var days []stretch
	for i := range weeks.of {
		if w := &weeks.of[i]; w.days != nil && w.seed == m.seed && w.start.Equal(start) && w.start.Location() == start.Location() {
			days = w.days
		}
	}
	if days == nil {
		days = m.week(start)
		w := &weeks.of[weeks.next]
		w.seed, w.start, w.days = m.seed, start, days
		weeks.next = (weeks.next + 1) % len(weeks.of)
	}
	i := sort.Search(len(days), func(i int) bool { return days[i].from.After(m.at) })
	s := days[max(i-1, 0)]
	return s, m.at.Sub(s.from).Hours()
}

// upSince is when the phone was last started: once a week, or a little more.
func (m moment) upSince() time.Time {
	of := func(start time.Time) time.Time {
		return start.Add(time.Duration((5 + 150*m.draw("started", start.Unix()/3600)) * float64(time.Hour))).Truncate(time.Second)
	}
	start := weekOf(m.at)
	if at := of(start); !at.After(m.at) {
		return at
	}
	return of(start.AddDate(0, 0, -7))
}

// charge is how full the battery is, from 0 to 1, and whether it is plugged in.
func (m moment) charge() (level float64, plugged bool) {
	s, hours := m.now()
	return s.after(hours), s.plugged
}
