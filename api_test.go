package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json/v2"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testAPI(t *testing.T, path string) *API {
	t.Helper()
	db, err := openStore(path, config())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return newAPI(config(), rand.Text(), db)
}

const first = "/v1/rooms/r1/"

func request(a *API, path string, body []byte) *httptest.ResponseRecorder {
	method := "POST"
	if body == nil {
		method = "GET"
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, req)
	return w
}
func begin(t *testing.T, a *API, path string) string {
	t.Helper()
	w := request(a, path+"begin", []byte("{}"))
	var v map[string]string
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || v["ticket"] == "" {
		t.Fatal(w.Code, w.Body.String())
	}
	return v["ticket"]
}
func post(t *testing.T, a *API, path, ticket string, s Snapshot, want int) Decision {
	t.Helper()
	s.Ticket = ticket
	w := request(a, path+"snapshot", encode(s))
	if w.Code != want {
		t.Fatal(w.Code, w.Body.String())
	}
	var d Decision
	if want == 200 && (json.Unmarshal(w.Body.Bytes(), &d) != nil || d.Next == "") {
		t.Fatal("invalid decision")
	}
	return d
}

func TestFreshnessAndIsolation(t *testing.T) {
	a := testAPI(t, filepath.Join(t.TempDir(), "state.db"))
	now := time.Now()
	a.now = func() time.Time { return now }
	old := begin(t, a, first)
	fresh := begin(t, a, first)
	second := "/v1/rooms/r2/"
	other := begin(t, a, second)
	d := post(t, a, first, fresh, sample("open", "heat"), 200)
	if d.Actions["t1"] != "off" {
		t.Fatal(d)
	}
	post(t, a, first, old, sample("closed", "off"), 409)
	post(t, a, first, fresh, sample("open", "off"), 409)
	post(t, a, second, other, Snapshot{Windows: map[string]string{"w1": "open", "w2": "closed"}, Modes: map[string]string{"t1": "off", "t2": "auto"}}, 200)
	check := post(t, a, first, d.Next, sample("closed", "off"), 200)
	if check.Actions["t1"] != "check" {
		t.Fatal(check)
	}
	reopen := begin(t, a, first)
	post(t, a, first, check.Next, sample("closed", "off"), 409)
	d = post(t, a, first, reopen, sample("open", "off"), 200)
	rooms, err := a.reports()
	if err != nil || rooms["r1"].State.Devices["t1"].Original != "heat" || rooms["r2"].State.Devices["t1"].Original != "off" {
		t.Fatal(err, rooms)
	}
	now = now.Add(ticketLife)
	post(t, a, first, d.Next, sample("closed", "off"), 409)
	for _, path := range []string{"/health", "/v1/status", "/v1/history"} {
		w := request(a, path, nil)
		if w.Code != 200 || strings.Contains(w.Body.String(), a.token) || strings.Contains(w.Body.String(), fresh) {
			t.Fatal(path)
		}
	}
}

func TestConcurrentDuplicate(t *testing.T) {
	a := testAPI(t, filepath.Join(t.TempDir(), "state.db"))
	s := sample("open", "heat")
	s.Ticket = begin(t, a, first)
	body := encode(s)
	var ok atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			w := request(a, first+"snapshot", body)
			if w.Code == 200 {
				ok.Add(1)
			} else if w.Code != 409 {
				t.Error(w.Code)
			}
		})
	}
	wg.Wait()
	entries, err := history(a.db)
	if ok.Load() != 1 || err != nil || len(entries) != 1 {
		t.Fatal("non-atomic request", ok.Load(), err)
	}
}

func TestValidation(t *testing.T) {
	a := testAPI(t, filepath.Join(t.TempDir(), "state.db"))
	for _, tc := range []struct {
		path, data string
		want       int
	}{
		{"begin", "null", 400}, {"begin", "{\"extra\":1}", 400},
		{"begin", strings.Repeat(" ", bodyLimit+1), 413}, {"bad", "{}", 404},
		{"snapshot", `{"ticket":"a","ticket":"b"}`, 400},
		{"snapshot", `{"ticket":"x","temperature":0}`, 400},
		{"snapshot", `{"ticket":"x","windows":{"w1":"closed"}}`, 422},
		{"snapshot", `{"ticket":"x","windows":{"w1":"unknown"},"modes":{"t1":"heat"}}`, 422},
		{"snapshot", `{"ticket":"x","windows":{"w1":"closed"},"modes":{"t1":"idle"}}`, 422},
		{"snapshot", `{"ticket":"x","windows":{"w1":"closed"},"modes":{"t1":"Inactive"}}`, 422},
	} {
		if w := request(a, first+tc.path, []byte(tc.data)); w.Code != tc.want {
			t.Fatal(tc, w.Code)
		}
	}
	for _, path := range []string{"/health", "/v1/status", "/v1/history", first + "begin", first + "snapshot"} {
		req := httptest.NewRequest("POST", path, nil)
		req.RemoteAddr = "127.0.0.1:1234"
		w := httptest.NewRecorder()
		a.ServeHTTP(w, req)
		if w.Code != 401 {
			t.Fatal(path, w.Code)
		}
		req.RemoteAddr = "192.0.2.1:1234"
		req.Header.Set("Authorization", "Bearer "+a.token)
		w = httptest.NewRecorder()
		a.ServeHTTP(w, req)
		if w.Code != 403 {
			t.Fatal(path, w.Code)
		}
	}
}

func TestActiveLabelsPauseAndRestore(t *testing.T) {
	c := config()
	room := c.Rooms["r1"]
	room.Thermostats = map[string][]string{"t1": {"off", "on"}}
	c.Rooms["r1"] = room
	db, err := openStore(filepath.Join(t.TempDir(), "state.db"), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	a := newAPI(c, rand.Text(), db)

	ticket := begin(t, a, first)
	post(t, a, first, ticket, sample("open", ""), 422)
	post(t, a, first, ticket, sample("open", "Unknown"), 422)
	pause := post(t, a, first, ticket, sample("open", " Aktiv "), 200)
	if pause.Actions["t1"] != "off" {
		t.Fatal(pause)
	}
	readOff := sample("open", "\u00a0Aus\u00a0")
	readOff.Readback = true
	post(t, a, first, pause.Next, readOff, 200)
	check := post(t, a, first, begin(t, a, first), sample("closed", " Inactive "), 200)
	if check.Actions["t1"] != "check" {
		t.Fatal(check)
	}
	restore := post(t, a, first, check.Next, sample("closed", "OFF"), 200)
	if restore.Actions["t1"] != "on" {
		t.Fatal(restore)
	}
	readOn := sample("closed", " On ")
	readOn.Readback = true
	post(t, a, first, restore.Next, readOn, 200)
	rooms, err := a.reports()
	if err != nil || len(rooms["r1"].State.Devices) != 0 || rooms["r1"].State.Modes["t1"] != "on" {
		t.Fatal(err, rooms["r1"].State)
	}

	inactive := post(t, a, first, begin(t, a, first), sample("open", " Inaktiv "), 200)
	closed := post(t, a, first, inactive.Next, sample("closed", " Aus "), 200)
	if inactive.Actions["t1"] != "none" || closed.Actions["t1"] != "none" {
		t.Fatal(inactive, closed)
	}
}

func TestLostResponseAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	a := testAPI(t, path)
	lost := post(t, a, first, begin(t, a, first), sample("open", "heat"), 200)
	a.db.Close()
	a = testAPI(t, path)
	post(t, a, first, lost.Next, sample("closed", "off"), 409)
	check := post(t, a, first, begin(t, a, first), sample("closed", "off"), 200)
	restore := post(t, a, first, check.Next, sample("closed", "off"), 200)
	if restore.Actions["t1"] != "heat" {
		t.Fatal(restore)
	}
	a.db.Close()
	c := config()
	delete(c.Rooms, "r1")
	if db, err := openStore(path, c); err == nil {
		db.Close()
		t.Fatal("room deletion lost pending action")
	}
	a = testAPI(t, path)
	post(t, a, first, begin(t, a, first), sample("closed", "heat"), 200)
	r, err := a.reports()
	if err != nil || len(r["r1"].State.Devices) > 0 {
		t.Fatal(err, r)
	}
}
