package main

import (
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
)

const ticketLife = 30 * time.Second
const bodyLimit = 64 << 10

type ticket struct {
	value    string
	deadline time.Time
	closed   bool
}

// Tickets are short-lived read barriers. Losing them invalidates all outstanding
// samples without losing a single committed automation or pending action.
type API struct {
	c       Config
	token   string
	db      *sql.DB
	now     func() time.Time
	mu      sync.Mutex
	tickets map[string]ticket
}

func newAPI(c Config, key string, db *sql.DB) *API {
	return &API{c: c, token: key, db: db, now: time.Now, tickets: map[string]ticket{}}
}

func (a *API) issue(id string, closed bool) string {
	t := ticket{rand.Text(), a.now().Add(ticketLife), closed}
	a.tickets[id] = t
	return t.value
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(encode(v))
}

func problem(w http.ResponseWriter, status int, msg string) {
	// Callers pass fixed messages. Never log the request, headers or input.
	slog.Warn("request rejected", "status", status, "reason", msg)
	reply(w, status, map[string]string{"error": msg})
}

func storageFailure(w http.ResponseWriter) {
	slog.Error("storage failure; inspect disk space and database integrity")
	problem(w, 503, "storage unavailable; start again with fresh readings")
}

func parseActiveLabel(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "off", "inactive", "aus", "inaktiv":
		return "off"
	case "on", "active", "ein", "aktiv":
		return "on"
	default:
		return ""
	}
}

func normalizeActiveModes(room Room, readings map[string]string) {
	for id, supported := range room.Thermostats {
		if !slices.Contains(supported, "on") {
			continue
		}
		if mode := parseActiveLabel(readings[id]); mode != "" {
			readings[id] = mode
		}
	}
}

// Report only fixed categories so diagnostics cannot disclose client input.
func readingFormat(value string, present bool) string {
	if !present {
		return "missing"
	}
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "":
		return "empty"
	case "0", "0.0", "0,0":
		return "numeric zero"
	case "1", "1.0", "1,0":
		return "numeric one"
	case "false", "no", "nein":
		return "negative boolean"
	case "true", "yes", "ja":
		return "positive boolean"
	case "closed", "close", "geschlossen", "window closed":
		return "closed label"
	case "open", "offen", "geöffnet", "window open":
		return "open label"
	case "contact detected", "contact is detected", "detected", "kontakt erkannt":
		return "contact detected label"
	case "contact not detected", "contact is not detected", "not detected", "kontakt nicht erkannt":
		return "contact not detected label"
	case "unknown", "unavailable", "null", "none", "<null>", "(null)", "unbekannt", "nicht verfügbar":
		return "unavailable label"
	case "heat", "heating", "cool", "cooling", "auto", "automatic":
		return "target mode label"
	default:
		if mode := parseActiveLabel(value); mode != "" {
			return mode + " label"
		}
		return "unrecognized"
	}
}

func logInvalidReadings(room Room, sample Snapshot) {
	windowFormats := make([]string, 0, len(room.Windows))
	for _, id := range room.Windows {
		value, present := sample.Windows[id]
		if value != "open" && value != "closed" {
			windowFormats = append(windowFormats, readingFormat(value, present))
		}
	}
	modeFormats := make([]string, 0, len(room.Thermostats))
	for id, supported := range room.Thermostats {
		value, present := sample.Modes[id]
		if !slices.Contains(supported, value) {
			modeFormats = append(modeFormats, readingFormat(value, present))
		}
	}
	slog.Info("invalid reading formats", "windows", windowFormats, "modes", modeFormats)
}

func (a *API) allowed(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.IsLoopback() || a.c.Network.Contains(addr)
}

func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !a.allowed(peer.Addr()) {
		problem(w, 403, "local clients only")
		return
	}
	auth := r.Header.Values("Authorization")
	if len(auth) != 1 || subtle.ConstantTimeCompare([]byte(auth[0]), []byte("Bearer "+a.token)) != 1 {
		problem(w, 401, "bearer token required")
		return
	}
	if r.URL.RawQuery != "" || r.URL.RawPath != "" || r.URL.ForceQuery {
		problem(w, 400, "use the exact endpoint path")
		return
	}
	switch r.URL.Path {
	case "/health", "/v1/status", "/v1/history":
		if r.Method != "GET" || r.ContentLength != 0 {
			problem(w, 405, "expected GET without body")
			return
		}
		a.read(w, r.URL.Path)
		return
	}
	parts := strings.Split(r.URL.Path, "/")
	if len(parts) != 5 || parts[1] != "v1" || parts[2] != "rooms" || (parts[4] != "begin" && parts[4] != "snapshot") {
		problem(w, 404, "unknown endpoint")
		return
	}
	id := parts[3]
	room, ok := a.c.Rooms[id]
	if !ok {
		problem(w, 404, "unknown room")
		return
	}
	if r.Method != "POST" {
		problem(w, 405, "expected POST")
		return
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" || err != nil || len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Encoding") != "" {
		problem(w, 415, "expected application/json")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, bodyLimit))
	var oversized *http.MaxBytesError
	if errors.As(err, &oversized) {
		problem(w, 413, "request exceeds 64 KiB")
		return
	}
	if err != nil {
		problem(w, 400, "incomplete body")
		return
	}
	strict := json.RejectUnknownMembers(true)
	if parts[4] == "begin" {
		var empty *struct{}
		if json.Unmarshal(data, &empty, strict) != nil || empty == nil {
			problem(w, 400, "send an empty JSON object")
			return
		}
		a.mu.Lock()
		value := a.issue(id, false)
		a.mu.Unlock()
		slog.Info("reading ticket issued")
		reply(w, 200, map[string]string{"ticket": value})
		return
	}
	var sample Snapshot
	if json.Unmarshal(data, &sample, strict) != nil || sample.Ticket == "" {
		problem(w, 400, "invalid snapshot; expected ticket, windows and modes")
		return
	}
	normalizeActiveModes(room, sample.Modes)
	if err = sample.validate(room); err != nil {
		logInvalidReadings(room, sample)
		problem(w, 422, err.Error())
		return
	}
	a.mu.Lock()
	t := a.tickets[id]
	now := a.now()
	if sample.Ticket != t.value || !now.Before(t.deadline) {
		a.mu.Unlock()
		problem(w, 409, "expired or superseded ticket; begin again and re-read all accessories")
		return
	}
	delete(a.tickets, id)
	result, err := record(a.db, a.c, id, sample, now, t.closed)
	if err == nil {
		result.Next = a.issue(id, !anyOpen(sample.Windows))
	}
	a.mu.Unlock()
	if err != nil {
		storageFailure(w)
		return
	}
	slog.Info("snapshot committed", "open", anyOpen(sample.Windows), "verified", room.Verified, "readback", sample.Readback)
	reply(w, 200, result)
}

type Report struct {
	Config Room     `json:"config"`
	State  State    `json:"state"`
	Issues []string `json:"issues"`
}

func (a *API) reports() (map[string]Report, error) {
	out := map[string]Report{}
	for id, r := range a.c.Rooms {
		s, err := load(a.db, id, r)
		if err != nil {
			return nil, err
		}
		out[id] = Report{r, s, s.warnings(r, a.now().Unix(), a.c.StaleMinutes)}
	}
	return out, nil
}

func (a *API) read(w http.ResponseWriter, path string) {
	switch path {
	case "/health":
		var ok int
		if err := a.db.QueryRow("SELECT count(*) FROM rooms").Scan(&ok); err != nil {
			storageFailure(w)
			return
		}
		reply(w, 200, map[string]string{"status": "ok"})
	case "/v1/history":
		entries, err := history(a.db)
		if err != nil {
			storageFailure(w)
			return
		}
		reply(w, 200, entries)
	default:
		reports, err := a.reports()
		if err != nil {
			storageFailure(w)
			return
		}
		reply(w, 200, reports)
	}
}
