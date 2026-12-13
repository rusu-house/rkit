package delivery

import (
	"bytes"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"rkit/internal/core"
)

type object = map[string]any

func obj(v any) object  { x, _ := v.(object); return x }
func array(v any) []any { x, _ := v.([]any); return x }
func str(v any) string  { x, _ := v.(string); return x }
func keys[T any](m map[string]T) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
func fallback(value, def string) string {
	if value != "" {
		return value
	}
	return def
}
func check(path string) error {
	for {
		info, err := os.Lstat(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("Symlink in install path: %s", path)
		}
		// Inspect each ancestor before cleaning ".." across a possible symlink.
		parent, _ := filepath.Split(path)
		parent = strings.TrimRight(parent, "/")
		if parent == "" {
			return nil
		}
		path = parent
	}
}
func exists(path string) bool  { _, err := os.Stat(path); return err == nil }
func regular(path string) bool { fi, err := os.Stat(path); return err == nil && fi.Mode().IsRegular() }
func old(path string) (string, error) {
	if err := check(path); err != nil {
		return "", err
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if !utf8.Valid(b) {
		return "", fmt.Errorf("%s: invalid UTF-8", path)
	}
	return string(b), err
}
func readObject(path string) (object, error) {
	if err := check(path); err != nil {
		return nil, err
	}
	v, err := core.ReadJSON(path)
	if os.IsNotExist(err) {
		return object{}, nil
	}
	if err != nil {
		return nil, err
	}
	if obj(v) == nil {
		return nil, fmt.Errorf("Config must be a JSON object: %s", path)
	}
	return obj(v), nil
}
func stamp() string {
	return strings.Replace(time.Now().UTC().Format("20060102-150405.000000000"), ".", "-", 1)
}

// Keep the .tmpXXXXXX format passed to release tools. A skill is renamed
// into place with the same umask as its siblings, a download stays private.
func stageDir(parent string, mode fs.FileMode) (string, error) {
	var seed [4]byte
	for i := 0; i < 100; i++ {
		if _, err := rand.Read(seed[:]); err != nil {
			return "", err
		}
		path := filepath.Join(parent, ".tmp"+base32.StdEncoding.EncodeToString(seed[:])[:6])
		if err := os.Mkdir(path, mode); !os.IsExist(err) {
			return path, err
		}
	}
	return "", fs.ErrExist
}

// Validate every affected path before making any changes. The executable
// stays available for retries while assets, hooks and baselines are written.
type change struct {
	path          string
	data          []byte
	mode          fs.FileMode
	archive       string
	remove, claim bool
}
type plan struct {
	first, normal, last []change
	err                 error
}

func (p *plan) file(path string, data []byte) { p.write(path, data, 0600, false) }
func (p *plan) write(path string, data []byte, mode fs.FileMode, late bool) {
	if p.err != nil {
		return
	}
	if p.err = check(path); p.err != nil {
		return
	}
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		p.err = err
		return
	}
	if err == nil && bytes.Equal(b, data) {
		if mode&0111 == 0 {
			return
		}
		info, err := os.Stat(path)
		if err != nil {
			p.err = err
			return
		}
		if info.Mode()&0111 != 0 {
			return
		}
	}
	c := change{path: path, data: data, mode: mode}
	if late {
		p.last = append(p.last, c)
	} else {
		p.normal = append(p.normal, c)
	}
}
func (p *plan) json(path string, value any, late bool) {
	if p.err != nil {
		return
	}
	data, err := core.EncodeJSON(value, true)
	if err != nil {
		p.err = err
		return
	}
	p.write(path, data, 0600, late)
}
func (p *plan) remove(path string) {
	if p.err != nil {
		return
	}
	if p.err = check(path); p.err != nil {
		return
	}
	if exists(path) {
		if !regular(path) {
			p.err = fmt.Errorf("Not a regular file: %s", path)
			return
		}
		p.normal = append(p.normal, change{path: path, remove: true})
	}
}
func (p *plan) retire(root string) {
	if p.err != nil {
		return
	}
	if p.err = check(root); p.err != nil {
		return
	}
	parent := filepath.Dir(root)
	backup := filepath.Join(filepath.Dir(parent), "rkit-skill-backups")
	if backup == parent || parent == "/" {
		p.err = errors.New("Move the backup directory outside the skill search path")
		return
	}
	if fi, err := os.Stat(backup); err == nil && !fi.IsDir() {
		p.err = fmt.Errorf("Backup path is not a directory: %s", backup)
		return
	}
	dest := filepath.Join(backup, stamp(), filepath.Base(root))
	if p.err = check(dest); p.err != nil {
		return
	}
	p.first = append(p.first, change{path: root, archive: dest})
}
func (p *plan) commit(dry bool) error {
	if p.err != nil {
		return p.err
	}
	tag := stamp()
	for _, c := range slices.Concat(p.first, p.normal, p.last) {
		switch {
		case c.archive != "":
			fmt.Printf("archive %s -> %s\n", c.path, c.archive)
		case c.remove:
			fmt.Println("remove", c.path)
		default:
			fmt.Println("write", c.path)
		}
		if !dry {
			if err := c.apply(tag); err != nil {
				return err
			}
		}
	}
	return nil
}
func (c change) apply(tag string) error {
	if err := check(c.path); err != nil {
		return err
	}
	if c.claim {
		root := filepath.Dir(c.path)
		dir := filepath.Dir(root)
		if err := os.MkdirAll(dir, 0777); err != nil {
			return err
		}
		stage, err := stageDir(dir, 0777)
		if err != nil {
			return err
		}
		defer os.RemoveAll(stage)
		if err := os.WriteFile(filepath.Join(stage, filepath.Base(c.path)), []byte("rkit\n"), 0666); err != nil {
			return err
		}
		if exists(root) {
			return fmt.Errorf("skill directory already exists: %s", root)
		}
		return os.Rename(stage, root)
	}
	if c.archive != "" {
		if err := check(c.archive); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(c.archive), 0777); err != nil {
			return err
		}
		return os.Rename(c.path, c.archive)
	}
	if fi, err := os.Stat(c.path); err == nil {
		original, err := os.ReadFile(c.path)
		if err != nil {
			return err
		}
		f, err := os.OpenFile(c.path+".bak-"+tag, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fi.Mode().Perm())
		if err != nil {
			return err
		}
		_, err = f.Write(original)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if c.remove {
		return os.Remove(c.path)
	}
	return durable(c.path, c.data, c.mode)
}
func durable(path string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0777); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".rkit-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

type marks struct{ begin, end string }

var agentsBlock = marks{"<!-- BEGIN rkit -->", "<!-- END rkit -->"}

func (m marks) wrap(body string) string {
	return m.begin + "\n" + strings.TrimRightFunc(body, unicode.IsSpace) + "\n" + m.end + "\n"
}
func (p *plan) block(path string, m marks, body string, remove bool) {
	if p.err != nil {
		return
	}
	text, err := old(path)
	if err != nil {
		p.err = err
		return
	}
	block := m.wrap(body)
	if remove {
		block = ""
	}
	// Normalize only the delimiters. Keep personal instructions outside the block.
	for _, mark := range []string{m.begin, m.end} {
		text = strings.ReplaceAll(text, strings.Replace(mark, "rkit", "ai-harness", 1), mark)
	}
	i, j := strings.Index(text, m.begin), strings.Index(text, m.end)
	switch {
	case i == -1 && j == -1:
		if remove {
			return
		}
		text = block + text
	case i >= 0 && i < j && strings.Count(text, m.begin) == 1 && strings.Count(text, m.end) == 1:
		text = text[:i] + block + strings.TrimPrefix(text[j+len(m.end):], "\n")
	default:
		p.err = fmt.Errorf("Invalid managed block in %s", path)
		return
	}
	if remove && text == "" {
		p.remove(path)
	} else {
		p.file(path, []byte(text))
	}
}
