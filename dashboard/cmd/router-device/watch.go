package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

const (
	pollTimeout = 20 * time.Second
	idleGrace   = 5 * time.Second
	reportLimit = 256 << 10
)

// systemd starts one worker per device on the first viewer. Neither the
// command nor the address comes from the marker or the HTTP process.
func watch(args []string) error {
	dir := os.Getenv("RUNTIME_DIRECTORY")
	if len(args) < 4 || !filepath.IsAbs(dir) || !filepath.IsAbs(args[0]) {
		return errors.New("expected marker, interval, command and address")
	}
	seconds, err := strconv.Atoi(args[1])
	if err != nil || seconds < 5 || seconds > 3600 {
		return errors.New("invalid poll interval")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	command := args[2:]
	var s *session
	closeSession := func() {
		if s != nil {
			s.close()
			s = nil
		}
	}
	defer closeSession()
	schedule(ctx, args[0], time.Duration(seconds)*time.Second, func(ctx context.Context, full bool) error {
		var data []byte
		var err error
		if command[0] == self {
			login := os.Getenv("CREDENTIALS_DIRECTORY")
			if login == "" {
				return errors.New("missing credentials directory")
			}
			if s == nil {
				s, err = newSession(command[1:], filepath.Join(login, "login"))
				if err != nil {
					return err
				}
			}
			report, err := s.poll(ctx, full)
			if err != nil {
				closeSession()
				return err
			}
			data, err = json.Marshal(report)
			if err != nil {
				return err
			}
		} else {
			data, err = plugin(ctx, command)
			if err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return publish(dir, data)
	})
	return nil
}

// Inspect local metadata only while the unit is running. Stop issuing queries
// immediately on disconnect, keeping the login briefly for tab changes.
func schedule(ctx context.Context, marker string, interval time.Duration, poll func(context.Context, bool) error) {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	ctx, cancel := context.WithCancel(ctx)
	var previous os.FileInfo
	var next, idle time.Time
	var retry time.Duration
	var done chan error
	full := true
	defer func() {
		cancel()
		if done != nil {
			<-done
		}
	}()
	for {
		now := time.Now()
		info, err := os.Lstat(marker)
		if err != nil || !info.Mode().IsRegular() {
			if idle.IsZero() {
				idle = now
			} else if now.Sub(idle) >= idleGrace {
				return
			}
			previous = nil
		} else {
			idle = time.Time{}
			if previous == nil || !os.SameFile(previous, info) || previous.ModTime() != info.ModTime() {
				// Refresh on return, but never bypass failure backoff.
				full = true
				if retry == 0 && done == nil {
					next = now
				}
			}
			previous = info
			if done == nil && !now.Before(next) && ctx.Err() == nil {
				done = make(chan error)
				go func(all bool) {
					sample, finish := context.WithTimeout(ctx, pollTimeout)
					defer finish()
					done <- poll(sample, all)
				}(full)
				// Don't accumulate ticker jitter or replay missed intervals.
				if now.Sub(next) >= interval {
					next = now
				}
				next, full = next.Add(interval), !full
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case err := <-done:
			done = nil
			if err != nil {
				retry = max(interval, min(2*retry, 2*time.Minute))
				next, full = time.Now().Add(retry), true
			} else {
				retry = 0
			}
		}
	}
}

type boundedReport struct{ data bytes.Buffer }

func (b *boundedReport) Write(p []byte) (int, error) {
	if len(p) > reportLimit-b.data.Len() {
		return 0, errors.New("report too large")
	}
	return b.data.Write(p)
}

func plugin(ctx context.Context, command []string) ([]byte, error) {
	var out boundedReport
	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	cmd.Stdout = &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return out.data.Bytes(), nil
}

func publish(dir string, data []byte) error {
	if len(data) == 0 || len(data) > reportLimit {
		return errors.New("invalid report size")
	}
	tmp, err := os.CreateTemp(dir, ".report.*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0640); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, "report.json"))
}
