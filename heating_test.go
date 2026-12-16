package main

import (
	"net/netip"
	"slices"
	"testing"
	"time"
)

func config() Config {
	return Config{Port: 8787, Network: netip.MustParsePrefix("127.0.0.0/8"), StaleMinutes: 60, Rooms: map[string]Room{
		"r1": {[]string{"w1"}, map[string][]string{"t1": {"off", "heat", "auto"}}, true},
		"r2": {[]string{"w1", "w2"}, map[string][]string{"t1": {"heat", "off"}, "t2": {"auto", "off"}}, true},
	}}
}

func sample(window, mode string) Snapshot {
	return Snapshot{Windows: map[string]string{"w1": window}, Modes: map[string]string{"t1": mode}}
}

func TestCycles(t *testing.T) {
	for _, original := range []string{"off", "heat", "auto"} {
		t.Run(original, func(t *testing.T) {
			var s State
			room := config().Rooms["r1"]
			step := func(n int64, w, m string, confirmed bool, want string) {
				t.Helper()
				got := s.observe(room, sample(w, m), 100+n, confirmed)
				if got.Actions["t1"] != want {
					t.Fatalf("step %d: want %s, got %v", n, want, got)
				}
			}
			step(0, "closed", "off", false, "none")
			if original == "off" {
				step(1, "open", original, false, "none")
			} else {
				step(1, "open", original, false, "off")
			}
			step(2, "open", "off", false, "none")
			step(3, "open", "heat", false, "off") // another automation intervenes
			if s.Devices["t1"].Original != original {
				t.Fatal("overwritten original")
			}
			step(4, "open", "off", false, "none")
			if original != "off" {
				step(5, "closed", "off", false, "check")
				step(6, "open", "off", true, "none") // reopen during confirmation
				step(7, "closed", "off", false, "check")
				step(8, "closed", "off", true, original)
				step(9, "closed", "off", true, "none")
				if s.Devices["t1"].Pending != original {
					t.Fatal("premature success")
				}
				step(10, "closed", "off", true, original)
			}
			step(11, "closed", original, false, "none")
			if len(s.Devices) != 0 {
				t.Fatal("not cleared on readback")
			}
		})
	}
}

func TestMultipleDevicesAndMissedEdges(t *testing.T) {
	var s State
	room := config().Rooms["r2"]
	step := func(w, v, t1, t2, x, y string, confirm bool) {
		t.Helper()
		reading := Snapshot{Windows: map[string]string{"w1": w, "w2": v}, Modes: map[string]string{"t1": t1, "t2": t2}}
		got := s.observe(room, reading, s.Seen+10, confirm)
		if got.Actions["t1"] != x || got.Actions["t2"] != y {
			t.Fatalf("actions %v", got)
		}
	}
	step("open", "closed", "heat", "auto", "off", "off", false)
	step("open", "open", "off", "auto", "none", "off", false)
	step("closed", "open", "off", "off", "none", "none", false)
	// A scheduled snapshot discovers the missing final close.
	step("closed", "closed", "off", "off", "check", "check", false)
	step("closed", "closed", "off", "off", "heat", "auto", true)
	step("closed", "closed", "heat", "off", "none", "auto", true)
	if len(s.Devices) != 1 || s.Devices["t2"].Original != "auto" {
		t.Fatal("mixed device state")
	}
	step("open", "closed", "heat", "off", "off", "none", false)
}

func TestFailedActionBoundedAndVisible(t *testing.T) {
	room := config().Rooms["r1"]
	var s State
	count := 0
	for n := int64(100); n < 500; n++ {
		if s.observe(room, sample("open", "heat"), n, false).Actions["t1"] == "off" {
			count++
		}
	}
	if count != maxAttempts || !slices.Contains(s.warnings(room, 500, 60), "retry_limit") {
		t.Fatal(count)
	}
	s.observe(room, sample("open", "off"), 501, false)
	if s.Devices["t1"].Attempts != 0 {
		t.Fatal("late success ignored")
	}
}

func TestStaleReadings(t *testing.T) {
	room := config().Rooms["r1"]
	for _, at := range []int64{90, 100 + int64(maxCycle/time.Second)} {
		var s State
		s.observe(room, sample("open", "heat"), 100, false)
		s.observe(room, sample("closed", "off"), at, false)
		got := s.observe(room, sample("closed", "off"), at+1, true)
		if got.Actions["t1"] != "none" || !s.Devices["t1"].Hold {
			t.Fatal("unsafe stale restore")
		}
		s.observe(room, sample("closed", "heat"), at+2, false)
		if len(s.Devices) != 0 {
			t.Fatal("manual resolution failed")
		}
	}
	room.Verified = false
	var s State
	if s.observe(room, sample("open", "heat"), 10, false).Actions["t1"] != "none" || len(s.Devices) > 0 {
		t.Fatal("unverified write")
	}
	if !slices.Contains(s.warnings(room, 71, 1), "snapshot_stale") {
		t.Fatal("silent sync loss")
	}
}

func TestActiveIsIndependentFromHeatingActivity(t *testing.T) {
	c := config()
	room := c.Rooms["r1"]
	room.Thermostats["t1"] = []string{"off", "on"}
	if err := c.validate(); err != nil {
		t.Fatal(err)
	}
	if sample("open", "heat").validate(room) == nil {
		t.Fatal("mixed Active and Heat")
	}
	var s State
	if s.observe(room, sample("open", "on"), 100, false).Actions["t1"] != "off" {
		t.Fatal("did not disable")
	}
	s.observe(room, sample("closed", "off"), 105, false)
	if s.observe(room, sample("closed", "off"), 106, true).Actions["t1"] != "on" {
		t.Fatal("did not restore Active")
	}
	room.Thermostats["t1"] = append(room.Thermostats["t1"], "heat")
	if c.validate() == nil {
		t.Fatal("accepted inconsistent accessory profile")
	}
}

func TestCloseOvertakesOff(t *testing.T) {
	room := config().Rooms["r1"]
	var s State
	s.observe(room, sample("open", "heat"), 100, false)
	s.observe(room, sample("closed", "heat"), 101, false)
	if !slices.Contains(s.warnings(room, 101, 60), "verify_late_off") {
		t.Fatal("lost potentially in-flight action")
	}
	late := sample("closed", "off")
	late.Readback = true
	if got := s.observe(room, late, 102, true); got.Actions["t1"] != "none" || s.Devices["t1"].Attempts != 0 {
		t.Fatal("readback must never issue an action")
	}
	if got := s.observe(room, sample("closed", "off"), 103, true); got.Actions["t1"] != "heat" {
		t.Fatal("late off could strand the thermostat")
	}
	s.observe(room, sample("closed", "heat"), 104, true)
	if len(s.Devices) != 0 {
		t.Fatal("confirmed restore still pending")
	}
}

func TestInvalidConfig(t *testing.T) {
	if config().validate() != nil {
		t.Fatal("valid config")
	}
	for _, edit := range []func(*Config){
		func(c *Config) { c.Rooms = nil }, func(c *Config) { c.Port = 80 }, func(c *Config) { c.StaleMinutes = 0 },
		func(c *Config) { c.Network = netip.MustParsePrefix("0.0.0.0/0") },
		func(c *Config) { c.Rooms["r1"].Windows[0] = "t1" },
		func(c *Config) { c.Rooms["r2"].Windows[1] = "w1" },
		func(c *Config) { c.Rooms["r1"].Thermostats["t1"] = []string{"heat"} },
		func(c *Config) { c.Rooms["r1"].Thermostats["t1"][1] = "idle" },
		func(c *Config) { c.Rooms["bad id"] = c.Rooms["r1"] },
	} {
		c := config()
		edit(&c)
		if c.validate() == nil {
			t.Fatal("invalid configuration accepted")
		}
	}
}
