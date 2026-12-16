package main

import (
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	_ "modernc.org/sqlite"
)

const schema = 2
const historyLimit = 256

var migrations = []string{
	"CREATE TABLE rooms (id TEXT PRIMARY KEY, config BLOB NOT NULL, state BLOB NOT NULL)",
	"CREATE TABLE history (seq INTEGER PRIMARY KEY, at INTEGER NOT NULL, room TEXT NOT NULL, actions BLOB NOT NULL, issues BLOB NOT NULL)",
}

func openStore(path string, c Config) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: abs, RawQuery: "_pragma=busy_timeout(3000)&_pragma=journal_mode(DELETE)&_pragma=synchronous(EXTRA)&_pragma=fullfsync(ON)&_txlock=immediate"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err = prepare(db, abs, c); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func prepare(db *sql.DB, path string, c Config) error {
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > schema {
		return errors.New("unsupported schema version")
	}
	var check string
	if err := db.QueryRow("PRAGMA quick_check").Scan(&check); err != nil || check != "ok" {
		return errors.New("database integrity check failed")
	}
	if version != 0 && version < schema {
		if _, err := db.Exec("VACUUM INTO ?", fmt.Sprintf("%s.before-v%d", path, version)); err != nil {
			return fmt.Errorf("migration backup failed: %w", err)
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for ; version < schema; version++ {
		if _, err = tx.Exec(migrations[version]); err != nil {
			return err
		}
		if _, err = tx.Exec(fmt.Sprintf("PRAGMA user_version=%d", version+1)); err != nil {
			return err
		}
	}
	rows, err := tx.Query("SELECT id,config,state FROM rooms")
	if err != nil {
		return err
	}
	defer rows.Close()
	var discard []string
	for rows.Next() {
		var id string
		var conf, data []byte
		if err = rows.Scan(&id, &conf, &data); err != nil {
			return err
		}
		var old Room
		var state State
		if json.Unmarshal(conf, &old) != nil || json.Unmarshal(data, &state) != nil || !state.valid(old) {
			return errors.New("invalid stored snapshot")
		}
		if !reflect.DeepEqual(old, c.Rooms[id]) {
			if len(state.Devices) != 0 {
				return errors.New("resolve pending ventilation before changing or removing a room")
			}
			discard = append(discard, id)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, id := range discard {
		if _, err = tx.Exec("DELETE FROM rooms WHERE id=?", id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s State) valid(r Room) bool {
	if s.Seen <= 0 || (Snapshot{Modes: s.Modes, Windows: s.Windows}).validate(r) != nil {
		return false
	}
	for id, d := range s.Devices {
		modes := r.Thermostats[id]
		if !r.Verified || !slices.Contains(modes, d.Original) || d.Since <= 0 || d.Attempts < 0 || d.Attempts > maxAttempts || d.Pending != "" && !slices.Contains(modes, d.Pending) {
			return false
		}
	}
	return true
}

type reader interface{ QueryRow(string, ...any) *sql.Row }

func load(db reader, id string, r Room) (State, error) {
	var s State
	var data []byte
	err := db.QueryRow("SELECT state FROM rooms WHERE id=?", id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err = json.Unmarshal(data, &s); err != nil || !s.valid(r) {
		return s, errors.New("invalid stored state")
	}
	return s, nil
}

func encode(v any) []byte {
	// Internal types contain only validated strings, integers, booleans and maps.
	data, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		panic(err)
	}
	return data
}

func record(db *sql.DB, c Config, id string, sample Snapshot, now time.Time, confirmed bool) (Decision, error) {
	tx, err := db.Begin()
	if err != nil {
		return Decision{}, err
	}
	defer tx.Rollback()
	r := c.Rooms[id]
	s, err := load(tx, id, r)
	if err != nil {
		return Decision{}, err
	}
	decision := s.observe(r, sample, now.Unix(), confirmed)
	if _, err = tx.Exec("INSERT OR REPLACE INTO rooms VALUES(?,?,?)", id, encode(r), encode(s)); err != nil {
		return Decision{}, err
	}
	if _, err = tx.Exec("INSERT INTO history(at,room,actions,issues) VALUES(?,?,?,?)", s.Seen, id, encode(decision.Actions), encode(s.warnings(r, s.Seen, c.StaleMinutes))); err != nil {
		return Decision{}, err
	}
	if _, err = tx.Exec("DELETE FROM history WHERE seq <= (SELECT max(seq) FROM history)-?", historyLimit); err != nil {
		return Decision{}, err
	}
	if err = tx.Commit(); err != nil {
		return Decision{}, err
	}
	return decision, nil
}

type Entry struct {
	At      int64             `json:"at"`
	Room    string            `json:"room"`
	Actions map[string]string `json:"actions"`
	Issues  []string          `json:"issues"`
}

func history(db *sql.DB) ([]Entry, error) {
	rows, err := db.Query("SELECT at,room,actions,issues FROM history ORDER BY seq DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []Entry
	for rows.Next() {
		var e Entry
		var a, i []byte
		if err = rows.Scan(&e.At, &e.Room, &a, &i); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(a, &e.Actions); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(i, &e.Issues); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}
