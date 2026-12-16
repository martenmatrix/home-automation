package main

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"
)

type Config struct {
	Port         int             `json:"port"`
	Network      netip.Prefix    `json:"network"`
	StaleMinutes int             `json:"stale_minutes"`
	Rooms        map[string]Room `json:"rooms"`
}

type Room struct {
	Windows     []string            `json:"windows"`
	Thermostats map[string][]string `json:"thermostats"`
	Verified    bool                `json:"mode_only_verified"`
}

var identifier = regexp.MustCompile("^[a-z][a-z0-9_]{0,31}$")
var credential = regexp.MustCompile("^[a-f0-9]{64}$")

func loadConfig(dir string) (Config, string, error) {
	var c Config
	raw, err := os.ReadFile(dir + "/config.json")
	if err != nil {
		return c, "", errors.New("cannot read config.json")
	}
	if err = json.Unmarshal(raw, &c, json.RejectUnknownMembers(true)); err != nil {
		return c, "", errors.New("invalid config.json: check JSON, field names, types and network prefix")
	}
	if err = c.validate(); err != nil {
		return c, "", err
	}
	key, err := os.ReadFile(dir + "/token")
	token := strings.TrimSpace(string(key))
	if err != nil || !credential.MatchString(token) {
		return c, "", errors.New("token must contain 32 random bytes encoded as lowercase hex")
	}
	return c, token, nil
}

func (c Config) validate() error {
	p := c.Network
	if !p.IsValid() || !p.Addr().Is4() || p != p.Masked() || !(p.Addr().IsPrivate() || p.Addr().IsLoopback()) || p.Bits() < 8 ||
		(p.Addr().As4()[0] == 172 && p.Bits() < 12) || (p.Addr().As4()[0] == 192 && p.Bits() < 16) {
		return errors.New("network must be a canonical private IPv4 subnet or loopback prefix")
	}
	if c.Port < 1024 || c.Port > 65535 || c.StaleMinutes < 1 || c.StaleMinutes > 1440 || len(c.Rooms) == 0 {
		return errors.New("require port 1024–65535, stale_minutes 1–1440 and at least one room")
	}
	for id, r := range c.Rooms {
		if !identifier.MatchString(id) || len(r.Windows) == 0 || len(r.Thermostats) == 0 {
			return errors.New("invalid room ID or empty window/thermostat list")
		}
		seen := map[string]bool{}
		for _, w := range r.Windows {
			if !identifier.MatchString(w) || seen[w] {
				return fmt.Errorf("invalid or duplicate window in %s", id)
			}
			seen[w] = true
		}
		for t, modes := range r.Thermostats {
			if !identifier.MatchString(t) || seen[t] || len(modes) < 2 || !slices.Contains(modes, "off") {
				return fmt.Errorf("invalid thermostat or missing off/enabled pair in %s", id)
			}
			if slices.Contains(modes, "on") && len(modes) != 2 {
				return fmt.Errorf("use off/on alone for Active in %s", id)
			}
			for i, m := range modes {
				if !slices.Contains([]string{"off", "on", "heat", "auto", "cool"}, m) || slices.Contains(modes[:i], m) {
					return fmt.Errorf("unknown or duplicate mode in %s", id)
				}
			}
		}
	}
	return nil
}
