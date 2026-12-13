package agents

import (
	"ai-harness/internal/core"
	"bufio"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

const poll = 100 * time.Millisecond

type channel string
type message = map[string]any

func inbox(run, assignment string) channel {
	return channel(filepath.Join(run, "claude-channel", fmt.Sprintf("%x", sha256.Sum256([]byte(assignment)))))
}
func (c channel) path(name string) string { return filepath.Join(string(c), name) }
func (c channel) read(name string) (string, error) {
	data, err := os.ReadFile(c.path(name))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(data)), err
}
func (c channel) remove(name string) error {
	err := os.Remove(c.path(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
func (c channel) lock(name string, wait time.Duration) (*os.File, error) {
	file, err := os.OpenFile(c.path(name), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for {
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return file, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(deadline) {
			file.Close()
			return nil, fmt.Errorf("%s: %w", file.Name(), err)
		}
		time.Sleep(poll)
	}
}
func (c channel) withTickets(update func() error) error {
	guard, err := c.lock(".tickets.lock", 10*time.Second)
	if err != nil {
		return err
	}
	defer guard.Close()
	return update()
}
func (c channel) ready() bool {
	info, err := os.Stat(c.path("ready"))
	return err == nil && info.Mode().IsRegular()
}

func Observe(run, assignment, session string, ended bool) error {
	c := inbox(run, assignment)
	if !c.ready() {
		return nil
	}
	return c.withTickets(func() error {
		if !c.ready() {
			return nil
		}
		if !ended {
			return core.AtomicText(c.path("session"), []byte(session))
		}
		current, err := c.read("session")
		if err != nil || current != session {
			return err
		}
		return c.remove("session")
	})
}

func quoted(s string) string { v, _ := core.EncodeJSON(s, false); return string(bytes.TrimSpace(v)) }
func Send(run, assignment, session, content string) error {
	c := inbox(run, assignment)
	if !c.ready() {
		return errors.New("Claude Code Channel is not ready")
	}
	// Preserve the original space-separated JSON encoding in the ticket hash.
	payload := fmt.Sprintf(`{"session_id": %s, "content": %s}`, quoted(session), quoted(content))
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))
	var connection string
	err := c.withTickets(func() error {
		var err error
		connection, err = c.read("ready")
		if err != nil {
			return err
		}
		current, err := c.read("session")
		if err != nil {
			return err
		}
		if connection == "" || current != session {
			return errors.New("Claude Code Channel is not bound to the requested session")
		}
		for _, ext := range []string{".wake", ".sending", ".sent"} {
			if _, err := os.Stat(c.path(key + ext)); err == nil {
				return nil
			}
		}
		return core.AtomicText(c.path(key+".wake"), []byte(payload))
	})
	if err != nil {
		return err
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		accepted := false
		err = c.withTickets(func() error {
			now, err := c.read("ready")
			if err != nil {
				return err
			}
			if now != connection {
				return errors.New("Claude Code Channel was disconnected")
			}
			if info, err := os.Stat(c.path(key + ".sent")); err == nil && info.Mode().IsRegular() {
				accepted = true
				return c.remove(key + ".sent")
			}
			current, err := c.read("session")
			if err != nil {
				return err
			}
			if current != session || !time.Now().Before(deadline) {
				if err := c.remove(key + ".wake"); err != nil {
					return err
				}
				return errors.New("Claude Code Channel did not confirm the wake write")
			}
			return nil
		})
		if accepted || err != nil {
			return err
		}
		time.Sleep(poll)
	}
}

func rpc(req message) (bool, message) {
	if req["method"] == "notifications/initialized" {
		return true, nil
	}
	id, ok := req["id"]
	if !ok {
		return false, nil
	}
	response := message{"jsonrpc": "2.0", "id": id}
	switch req["method"] {
	case "initialize":
		params, _ := req["params"].(message)
		version, _ := params["protocolVersion"].(string)
		if !slices.Contains([]string{"2025-03-26", "2025-06-18", "2025-11-25"}, version) {
			version = "2025-11-25"
		}
		response["result"] = message{
			"protocolVersion": version,
			"capabilities":    message{"experimental": message{"claude/channel": message{}}},
			"serverInfo":      message{"name": "ai-harness-inbox", "version": "1.0.0"},
			"instructions":    "This local Channel wakes a worker to check its rkit inbox.",
		}
	case "ping":
		response["result"] = message{}
	default:
		response["error"] = message{"code": -32601, "message": "Method not found"}
	}
	return false, response
}
func writeMessage(output io.Writer, msg message) error {
	data, err := core.EncodeJSON(msg, false)
	if err != nil {
		return err
	}
	_, err = output.Write(data)
	return err
}
func (c channel) clear() error {
	for _, name := range []string{"ready", "session"} {
		if err := c.remove(name); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(string(c))
	if err != nil {
		return err
	}
	for _, e := range entries {
		switch filepath.Ext(e.Name()) {
		case ".wake", ".sent", ".sending":
			if err := c.remove(e.Name()); err != nil {
				return err
			}
		}
	}
	return nil
}
func (c channel) deliver(output io.Writer) error {
	entries, err := os.ReadDir(string(c))
	if err != nil {
		return err
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".wake" {
			continue
		}
		err := c.withTickets(func() error {
			ticket := c.path(e.Name())
			if info, err := os.Stat(ticket); err != nil || !info.Mode().IsRegular() {
				return nil
			}
			payload, err := core.Object(ticket)
			if err != nil {
				return err
			}
			session, err := c.read("session")
			if err != nil {
				return err
			}
			if session == "" || payload["session_id"] != session {
				return c.remove(e.Name())
			}
			base := strings.TrimSuffix(ticket, ".wake")
			if err := os.Rename(ticket, base+".sending"); err != nil {
				return err
			}
			msg := message{"jsonrpc": "2.0", "method": "notifications/claude/channel", "params": message{"content": payload["content"]}}
			if err := writeMessage(output, msg); err != nil {
				return err
			}
			return os.Rename(base+".sending", base+".sent")
		})
		if err != nil {
			return err
		}
	}
	return nil
}

type line struct {
	data []byte
	err  error
}

func readLines(input io.Reader, done <-chan struct{}) <-chan line {
	lines := make(chan line)
	go func() {
		defer close(lines)
		reader := bufio.NewReader(input)
		for {
			data, err := reader.ReadBytes('\n')
			select {
			case lines <- line{data, err}:
			case <-done:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return lines
}
func (c channel) serve(input io.Reader, output io.Writer) (result error) {
	if err := os.MkdirAll(string(c), 0700); err != nil {
		return err
	}
	lock, err := c.lock(".server.lock", 0)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := c.withTickets(c.clear); err != nil {
		return err
	}
	id, err := core.UUID()
	if err != nil {
		return err
	}
	initialized := false
	defer func() {
		if initialized {
			err := c.withTickets(func() error { return c.remove("ready") })
			if result == nil {
				result = err
			}
		}
	}()
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	done := make(chan struct{})
	defer close(done)
	requests := readLines(input, done)
	for {
		select {
		case item := <-requests:
			if item.err == io.EOF {
				return nil
			}
			if item.err != nil {
				return item.err
			}
			if len(item.data) <= 1 {
				continue
			}
			raw, err := core.DecodeJSON(item.data)
			if err != nil {
				return err
			}
			req, _ := raw.(message)
			start, response := rpc(req)
			if response != nil {
				if err := writeMessage(output, response); err != nil {
					return err
				}
			}
			if start {
				if err := core.AtomicText(c.path("ready"), []byte(id)); err != nil {
					return err
				}
				initialized = true
			}
		case <-ticker.C:
		}
		if initialized {
			if err := c.deliver(output); err != nil {
				return err
			}
		}
	}
}

func Channel(args []string) int {
	const usage = "claude-channel RUN_DIR ASSIGNMENT_ID"
	if slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		fmt.Println(usage)
		return 0
	}
	if len(args) != 2 {
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	if err := inbox(args[0], args[1]).serve(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	return 0
}
