package main

import (
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestAbruptExit(t *testing.T) {
	if path := os.Getenv("VENTKEEPER_CRASH_DB"); path != "" {
		a := testAPI(t, path)
		if _, err := record(a.db, a.c, "r1", sample("open", "heat"), time.Now(), false); err != nil {
			t.Fatal(err)
		}
		// Force dirty pages out of the cache, then kill the process without rollback.
		if _, err := a.db.Exec("PRAGMA cache_size=2"); err != nil {
			t.Fatal(err)
		}
		tx, err := a.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec("DELETE FROM rooms"); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec("INSERT INTO history VALUES(2,1,'r1',zeroblob(524288),zeroblob(524288))"); err != nil {
			t.Fatal(err)
		}
		if err = syscall.Kill(os.Getpid(), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		return
	}
	path := filepath.Join(t.TempDir(), "state.db")
	cmd := exec.Command(os.Args[0], "-test.run=^TestAbruptExit$")
	cmd.Env = append(os.Environ(), "VENTKEEPER_CRASH_DB="+path)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("expected hard kill, got %v %s", err, out)
	}
	a := testAPI(t, path)
	s, err := load(a.db, "r1", a.c.Rooms["r1"])
	if err != nil || s.Devices["t1"].Original != "heat" || s.Devices["t1"].Pending != "off" {
		t.Fatal(s, err)
	}
	if entries, err := history(a.db); err != nil || len(entries) != 1 {
		t.Fatal("torn history", err)
	}
}

func TestMigrationAndRetention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(migrations[0] + "; PRAGMA user_version=1"); err != nil {
		t.Fatal(err)
	}
	r := config().Rooms["r1"]
	var s State
	s.observe(r, sample("open", "auto"), 100, false)
	if _, err = db.Exec("INSERT INTO rooms VALUES(?,?,?)", "r1", encode(r), encode(s)); err != nil {
		t.Fatal(err)
	}
	db.Close()
	a := testAPI(t, path)
	backup, err := sql.Open("sqlite", path+".before-v1?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer backup.Close()
	var version int
	if err = backup.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 1 {
		t.Fatal("backup missing", err)
	}
	if s, err = load(a.db, "r1", r); err != nil || s.Devices["t1"].Original != "auto" {
		t.Fatal("migration lost state", err)
	}
	for _, pragma := range []string{"synchronous", "user_version"} {
		var got int
		if err = a.db.QueryRow("PRAGMA " + pragma).Scan(&got); err != nil || got != map[string]int{"synchronous": 3, "user_version": schema}[pragma] {
			t.Fatal(pragma, got, err)
		}
	}
	for i := range historyLimit + 3 {
		if _, err = record(a.db, a.c, "r1", sample("open", "off"), time.Unix(int64(101+i), 0), false); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := history(a.db)
	if err != nil || len(entries) != historyLimit || entries[historyLimit-1].At != 104 {
		t.Fatal(len(entries), err)
	}
	if _, err = a.db.Exec("PRAGMA user_version=99"); err != nil {
		t.Fatal(err)
	}
	a.db.Close()
	if b, err := openStore(path, config()); err == nil {
		b.Close()
		t.Fatal("accepted future schema")
	}
}
