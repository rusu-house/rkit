package dispatch

import (
	"ai-harness/internal/config"
	"ai-harness/internal/core"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func reapInterval() time.Duration {
	n, err := strconv.ParseUint(strings.TrimSpace(os.Getenv("AI_HARNESS_REAPER_INTERVAL")), 10, 64)
	if err != nil {
		return time.Minute
	}
	return time.Duration(min(3600, max(1, n))) * time.Second
}

var watchArgs = []string{"dispatch-worker", "reap", "--watch"}

func SpawnReaper() {
	if config.WorkerReap.Mode() == "off" || os.Getenv("HERDR_ENV") != "1" {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(exe, watchArgs...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if cmd.Start() == nil {
		cmd.Process.Release()
	}
}

type binaryID struct {
	inode          uint64
	modified, size int64
}

func binaryIDs(paths []string) []binaryID {
	ids := make([]binaryID, len(paths))
	for i, p := range paths {
		if info, err := os.Stat(p); err == nil {
			ids[i] = binaryID{info.Sys().(*syscall.Stat_t).Ino, info.ModTime().UnixNano(), info.Size()}
		}
	}
	return ids
}

func watchReaper() int {
	if err := os.MkdirAll(core.StateRoot(), 0777); err != nil {
		return fail(1, err)
	}
	path := watchPath("reaper", "lock")
	guard, err := lock(path, 0)
	if err != nil {
		return 0
	}
	defer func() {
		if guard != nil {
			guard.Close()
		}
	}()
	exe, err := os.Executable()
	if err != nil {
		return fail(1, err)
	}
	paths := []string{exe}
	if home := os.Getenv("HOME"); filepath.IsAbs(home) {
		paths = []string{core.InstalledBin(home), exe}
	}
	born := binaryIDs(paths)
	if guard.Truncate(0) == nil {
		guard.WriteString(compact(object{"pid": os.Getpid(), "program": exe, "since": core.Timestamp(), "inode": born[len(born)-1].inode}))
	}
	interval := reapInterval()
	failures, confirming := 0, false
	last := time.Now().UTC()
	for {
		if current := binaryIDs(paths); !slices.Equal(current, born) {
			var changed []string
			for i, id := range current {
				if id != born[i] {
					changed = append(changed, paths[i])
				}
			}
			for _, p := range append(changed, paths...) {
				if regular(p) {
					_ = syscall.Exec(p, append([]string{p}, watchArgs...), os.Environ())
				}
			}
			born = current
		}
		if gap := (time.Now().UTC().Sub(last) - interval) / time.Minute; gap >= 5 {
			_ = core.AppendEvent(core.StateRoot(), "watch.gap", "watcher", object{"from": instant(last), "minutes": gap}, 0600)
		}
		result, err := reap(true)
		switch {
		case err != nil:
			failures++
			if failures >= 3 {
				return 1
			}
		case result["watching"] == 0:
			if confirming {
				return 0
			}
			guard.Close()
			guard, err = lock(path, 0)
			if err != nil {
				return 0
			}
			confirming = true
			continue
		default:
			failures, confirming = 0, false
		}
		last = time.Now().UTC()
		poll(interval)
	}
}
