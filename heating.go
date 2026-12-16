package main

import (
	"errors"
	"slices"
	"time"
)

// Each sample is a complete, post-ticket observation, never an edge event.
type Snapshot struct {
	Ticket   string            `json:"ticket"`
	Windows  map[string]string `json:"windows"`
	Modes    map[string]string `json:"modes"`
	Readback bool              `json:"readback,omitzero"`
}

func (s Snapshot) validate(r Room) error {
	if len(s.Windows) != len(r.Windows) || len(s.Modes) != len(r.Thermostats) {
		return errors.New("expected all and only the configured windows and thermostats")
	}
	for _, id := range r.Windows {
		if s.Windows[id] != "open" && s.Windows[id] != "closed" {
			return errors.New("window must be open or closed")
		}
	}
	for id, modes := range r.Thermostats {
		if !slices.Contains(modes, s.Modes[id]) {
			return errors.New("missing or unsupported target mode")
		}
	}
	return nil
}

type Device struct {
	Original    string `json:"original"`
	Since       int64  `json:"since"`
	Pending     string `json:"pending"`
	Attempts    int    `json:"attempts"`
	RetryAt     int64  `json:"retry_at"`
	Hold        bool   `json:"manual_review"`
	SettleUntil int64  `json:"settle_until"`
}

type State struct {
	Seen    int64             `json:"seen"`
	Windows map[string]string `json:"windows"`
	Modes   map[string]string `json:"modes"`
	Devices map[string]Device `json:"devices"`
}

type Decision struct {
	Actions map[string]string `json:"actions"`
	Next    string            `json:"next"`
}

const (
	maxCycle    = 24 * time.Hour
	maxAttempts = 5
)

func anyOpen(windows map[string]string) bool {
	for _, v := range windows {
		if v == "open" {
			return true
		}
	}
	return false
}

// Only the immediate successor of a closed observation may authorize a restore.
// A fresh begin or a process restart always resets that permission.
func (s *State) observe(r Room, sample Snapshot, now int64, confirmed bool) Decision {
	if s.Devices == nil {
		s.Devices = map[string]Device{}
	}
	open := anyOpen(sample.Windows)
	result := Decision{Actions: make(map[string]string)}
	for id, actual := range sample.Modes {
		result.Actions[id] = "none"
		if !r.Verified {
			continue
		}
		d, active := s.Devices[id]
		if !active {
			if !open {
				continue
			}
			d = Device{Original: actual, Since: now}
		}
		if now < s.Seen || now < d.Since || now-d.Since >= int64(maxCycle/time.Second) {
			d.Hold = true
		}
		// A close can overtake an in-flight off write. Keep the original
		// briefly so a late off readback cannot strand the thermostat.
		if !open && actual == d.Original && d.Pending == "off" && d.Original != "off" {
			d.SettleUntil = now + int64(ticketLife/time.Second)
		}
		if open || actual != d.Original {
			if !open && d.SettleUntil != 0 && now > d.SettleUntil {
				d.Hold = true // late write and manual changes are indistinguishable
			}
			d.SettleUntil = 0
		}
		desired := d.Original
		if open {
			desired = "off"
		}
		if actual == desired {
			if !open && now >= d.SettleUntil {
				delete(s.Devices, id)
				continue
			}
			d.Pending = ""
			d.Attempts = 0
			d.RetryAt = 0
		} else {
			if desired != d.Pending {
				d.Pending = desired
				d.Attempts = 0
				d.RetryAt = 0
			}
			switch {
			case sample.Readback || d.Attempts >= maxAttempts || now < d.RetryAt:
			// Wait for a later observation. No background writer exists.
			case desired != "off" && d.Hold:
			// Only a human or existing controller may resolve an expired restore.
			case desired != "off" && !confirmed:
				result.Actions[id] = "check"
			default:
				result.Actions[id] = desired
				d.RetryAt = now + (2 << d.Attempts)
				d.Attempts++
			}
		}
		s.Devices[id] = d
	}
	s.Windows = sample.Windows
	s.Modes = sample.Modes
	s.Seen = now
	return result
}

func (s State) warnings(r Room, now int64, stale int) []string {
	var issues []string
	if !r.Verified {
		issues = append(issues, "mode_only_unverified")
	}
	if s.Seen == 0 {
		issues = append(issues, "no_snapshot")
	} else if now < s.Seen || now-s.Seen >= int64(stale*60) {
		issues = append(issues, "snapshot_stale")
	}
	for _, d := range s.Devices {
		if d.SettleUntil != 0 {
			issues = append(issues, "verify_late_off")
		}
		if d.Hold || now < d.Since || now-d.Since >= int64(maxCycle/time.Second) {
			issues = append(issues, "manual_review")
		}
		if d.Pending != "" {
			switch {
			case d.Attempts >= maxAttempts:
				issues = append(issues, "retry_limit")
			case d.Attempts == 0:
				issues = append(issues, "awaiting_confirmation")
			case now >= d.RetryAt:
				issues = append(issues, "readback_overdue")
			default:
				issues = append(issues, "awaiting_readback")
			}
		}
	}
	slices.Sort(issues)
	return slices.Compact(issues)
}
