package install

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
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

	"rkit/internal/core"
)

type object = map[string]any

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
func exists(path string) bool { _, err := os.Stat(path); return err == nil }
func old(path string) (string, error) {
	if err := check(path); err != nil {
		return "", err
	}
	text, err := core.ReadText(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	return text, err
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
	if core.Obj(v) == nil {
		return nil, fmt.Errorf("Config must be a JSON object: %s", path)
	}
	return core.Obj(v), nil
}
func stamp() string {
	return strings.Replace(time.Now().UTC().Format("20060102-150405.000000000"), ".", "-", 1)
}

// Keep the .tmpXXXXXX format passed to release tools. A skill is renamed
// into place with the same umask as its siblings, a download stays private.
func stageDir(parent string, mode fs.FileMode) (string, error) {
	var seed [4]byte
	for range 100 {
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

type changeKind uint8

const (
	writeFile changeKind = iota
	removeFile
	archiveSkill
	claimSkill
)

type change struct {
	path    string
	data    []byte
	before  [sha256.Size]byte
	mode    fs.FileMode
	kind    changeKind
	archive string
}

// A preview is rebuilt on confirmation. Ignore the archive destination
// because its timestamp is generated afresh for each plan.
func (c change) matches(other change) bool {
	return c.kind == other.kind && c.path == other.path && c.mode == other.mode &&
		c.before == other.before && bytes.Equal(c.data, other.data)
}

// Validate every affected path before making any changes. The executable
// stays available for retries while assets, hooks and baselines are written.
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
	c := change{kind: writeFile, path: path, data: data, mode: mode}
	if err == nil {
		c.before = sha256.Sum256(b)
	}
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
		if !core.IsFile(path) {
			p.err = fmt.Errorf("Not a regular file: %s", path)
			return
		}
		b, err := os.ReadFile(path)
		if err != nil {
			p.err = err
			return
		}
		p.normal = append(p.normal, change{kind: removeFile, path: path, before: sha256.Sum256(b)})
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
	p.first = append(p.first, change{kind: archiveSkill, path: root, archive: dest})
}
func (p *plan) changes() []change     { return slices.Concat(p.first, p.normal, p.last) }
func (p *plan) commit(dry bool) error { return p.execute(dry, true) }
func (p *plan) execute(dry, list bool) error {
	if p.err != nil {
		return p.err
	}
	tag := stamp()
	for _, c := range p.changes() {
		if list {
			switch c.kind {
			case archiveSkill:
				fmt.Printf("archive %s -> %s\n", c.path, c.archive)
			case removeFile:
				fmt.Println("remove", c.path)
			default:
				fmt.Println("write", c.path)
			}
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
	switch c.kind {
	case claimSkill:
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
	case archiveSkill:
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
	if c.kind == removeFile {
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
