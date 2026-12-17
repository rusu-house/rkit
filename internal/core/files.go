// Package core contains the shared on-disk protocol used by CLI commands.
package core

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"rkit/internal/agent"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

func PrivateDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	return os.Chmod(path, 0700)
}

// Lock uses the same flock as fs2. Keep the handle open through the entire
// read, compare and write cycle. Never unlink or rename this lock file.
func Lock(path string, blocking bool) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0666)
	if err != nil {
		return nil, err
	}
	op := syscall.LOCK_EX
	if !blocking {
		op |= syscall.LOCK_NB
	}
	for {
		err = syscall.Flock(int(f.Fd()), op)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func AtomicText(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0777); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// EncodeJSON includes the final newline used by both the ledgers and the CLI.
func EncodeJSON(v any, pretty bool) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if pretty {
		enc.SetIndent("", "  ")
	}
	err := enc.Encode(v)
	return buf.Bytes(), err
}

func PrintJSON(v any, pretty bool) error {
	data, err := EncodeJSON(v, pretty)
	if err == nil {
		_, err = os.Stdout.Write(data)
	}
	return err
}
func AtomicJSON(path string, v any) error {
	data, err := EncodeJSON(v, true)
	if err != nil {
		return err
	}
	return AtomicText(path, data)
}

func AppendJSON(path string, v any, mode os.FileMode) error {
	data, err := EncodeJSON(v, false)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

func AppendEvent(dir, kind, actor string, fields map[string]any, mode os.FileMode) error {
	entry := map[string]any{"type": kind, "actor": actor}
	maps.Copy(entry, fields)
	if _, ok := entry["event_id"]; !ok {
		id, err := UUID()
		if err != nil {
			return err
		}
		entry["event_id"] = id
	}
	if _, ok := entry["at"]; !ok {
		entry["at"] = Timestamp()
	}
	return AppendJSON(filepath.Join(dir, "events.jsonl"), entry, mode)
}

// ComponentFired records an enforcement decision for later measurement.
func ComponentFired(component, rule, target, mode string) error {
	root := StateRoot()
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	return AppendEvent(root, "component.fired", "hook", map[string]any{"component": component, "rule": rule, "target": Sanitize(target, 120), "mode": mode}, 0600)
}

func DecodeJSON(data []byte) (any, error) {
	if !utf8.Valid(data) {
		return nil, errors.New("invalid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) {
			var reason string
			switch {
			case strings.HasSuffix(err.Error(), "looking for beginning of object key string"):
				reason = "key must be a string"
			case strings.Contains(err.Error(), " in literal "):
				reason = "expected ident"
			default:
				return nil, err
			}
			before := data[:syntax.Offset-1]
			return nil, fmt.Errorf("%s at line %d column %d", reason, bytes.Count(before, []byte{'\n'})+1, len(before)-bytes.LastIndexByte(before, '\n'))
		}
		return nil, err
	}
	if len(bytes.Trim(data[dec.InputOffset():], " \t\n\r")) != 0 {
		return nil, errors.New("trailing characters")
	}
	return v, nil
}

// ReadText reads a UTF-8 file. Its errors name the path.
func ReadText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err == nil && !utf8.Valid(data) {
		err = fmt.Errorf("%s: invalid UTF-8", path)
	}
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func ReadJSON(path string) (any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	v, err := DecodeJSON(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return v, nil
}

func Object(path string) (map[string]any, error) {
	v, err := ReadJSON(path)
	if err != nil {
		return nil, err
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s must contain a JSON object", path)
	}
	return obj, nil
}

func Timestamp() string { return time.Now().UTC().Format("2006-01-02T15:04:05-07:00") }
func UUID() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	buf[6] = (buf[6] & 0xf) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	return hex.EncodeToString(buf[:]), nil
}

func ExpandHome(path string) string {
	if home, ok := os.LookupEnv("HOME"); ok {
		if path == "~" {
			return home
		}
		if rest, ok := strings.CutPrefix(path, "~/"); ok {
			return filepath.Join(home, rest)
		}
	}
	return path
}

func StateRoot() string {
	if root := os.Getenv("RKIT_STATE_DIR"); root != "" {
		return ExpandHome(root)
	}
	root := ExpandHome(os.Getenv("XDG_STATE_HOME"))
	if !filepath.IsAbs(root) {
		root = "~/.local/state"
	}
	return filepath.Join(ExpandHome(root), "rkit")
}

func CallerSession() string {
	for _, key := range append([]string{"RKIT_CALLER_SESSION"}, agent.SessionKeys()...) {
		if s := os.Getenv(key); s != "" {
			return s
		}
	}
	return ""
}
