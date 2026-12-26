package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func TestWatchDemand(t *testing.T) {
	active := filepath.Join(t.TempDir(), "active")
	show := func() {
		if err := os.WriteFile(active, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	hide := func() {
		if err := os.Remove(active); err != nil {
			t.Fatal(err)
		}
	}
	synctest.Test(t, func(t *testing.T) {
		var calls []bool
		var times []time.Duration
		start := time.Now()
		poll := func(_ context.Context, full bool) error {
			calls = append(calls, full)
			times = append(times, time.Since(start))
			return nil
		}
		done := make(chan struct{})
		go func() {
			schedule(t.Context(), active, 5*time.Second, poll)
			close(done)
		}()
		time.Sleep(time.Second)
		show()
		time.Sleep(11 * time.Second)
		hide()
		time.Sleep(4500 * time.Millisecond)
		show()
		time.Sleep(time.Second)
		hide()
		<-done
		if !slices.Equal(calls, []bool{true, false, true, true}) ||
			times[0] < time.Second || times[0] > 1250*time.Millisecond ||
			times[1]-times[0] != 5*time.Second || times[2]-times[1] != 5*time.Second ||
			times[3] < 16500*time.Millisecond || times[3] > 16750*time.Millisecond {
			t.Fatalf("unexpected full/fast samples or idle traffic: %v at %v", calls, times)
		}
	})
}

func TestPluginFixture(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "--" {
		return
	}
	switch os.Args[len(os.Args)-1] {
	case "192.0.2.7":
		fmt.Print(`{"version":1}`)
	case "too-large":
		os.Stdout.Write(bytes.Repeat([]byte("X"), reportLimit+1))
	case "failure":
		fmt.Print(`{"version":1}`)
		os.Exit(1)
	case "hang":
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

func TestWatchPluginPublication(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func(mode string, timeout time.Duration) ([]byte, error) {
		ctx, cancel := context.WithTimeout(t.Context(), timeout)
		defer cancel()
		return plugin(ctx, []string{exe, "-test.run=^TestPluginFixture$", "--", mode})
	}
	dir := t.TempDir()
	data, err := run("192.0.2.7", 10*time.Second)
	if err != nil || string(data) != `{"version":1}` {
		t.Fatalf("unexpected plugin result %s: %v", data, err)
	}
	if err := publish(dir, data); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"failure", "too-large", "hang"} {
		timeout := 10 * time.Second
		if mode == "hang" {
			timeout = 50 * time.Millisecond
		}
		if _, err := run(mode, timeout); err == nil {
			t.Errorf("accepted %s", mode)
		}
	}
	if publish(dir, nil) == nil || publish(dir, make([]byte, reportLimit+1)) == nil {
		t.Fatal("published invalid size")
	}
	got, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("lost last good report")
	}
}

func TestWatchFailureAndIdleCancellation(t *testing.T) {
	active := filepath.Join(t.TempDir(), "active")
	if err := os.WriteFile(active, nil, 0600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		var attempts []time.Time
		poll := func(ctx context.Context, full bool) error {
			if !full {
				t.Error("reused a failed session")
			}
			attempts = append(attempts, time.Now())
			if len(attempts) == 1 {
				return errors.New("offline")
			}
			<-ctx.Done()
			return ctx.Err()
		}
		start := time.Now()
		go func() {
			time.Sleep(42 * time.Second)
			if err := os.Remove(active); err != nil {
				t.Error(err)
			}
		}()
		schedule(t.Context(), active, 5*time.Second, poll)
		if len(attempts) != 3 || attempts[1].Sub(start) < 5*time.Second ||
			attempts[2].Sub(attempts[1]) < 30*time.Second || time.Since(start) > 48*time.Second {
			t.Fatalf("deadlines, backoff or idle cancellation: %v over %s", attempts, time.Since(start))
		}
	})
}
