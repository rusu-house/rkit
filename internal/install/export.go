package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"unicode"

	assets "rkit"
	"rkit/internal/core"
)

// The work directory lives inside skills, so renames never cross devices.
// Keep displaced directories until the instructions have been committed.
type journal struct {
	skills, work string
	ops          []operation
	stuck        bool
}
type operation struct {
	path, aside     string
	created, placed bool
}

func (j *journal) mkdir(path string) error {
	if exists(path) {
		return nil
	}
	parent := filepath.Dir(path)
	if parent != path {
		if err := j.mkdir(parent); err != nil {
			return err
		}
	}
	if err := os.Mkdir(path, 0777); err != nil {
		return err
	}
	j.ops = append(j.ops, operation{path: path, created: true})
	return nil
}
func (j *journal) start() error {
	if err := j.mkdir(j.skills); err != nil {
		return fmt.Errorf("Cannot create skills directory %s: %w", j.skills, err)
	}
	work, err := os.MkdirTemp(j.skills, ".rkit-")
	if err != nil {
		return fmt.Errorf("Cannot create working directory in %s: %w", j.skills, err)
	}
	j.work = work
	j.ops = append(j.ops, operation{path: work})
	return nil
}
func (j *journal) undo(start int) error {
	for len(j.ops) > start {
		op := j.ops[len(j.ops)-1]
		var err error
		switch {
		case op.created:
			err = os.Remove(op.path)
			if errors.Is(err, syscall.ENOTEMPTY) || os.IsNotExist(err) {
				err = nil
			}
		case op.placed:
			var dir string
			dir, err = os.MkdirTemp(j.work, "taken-back-")
			if err == nil {
				err = os.Rename(op.path, filepath.Join(dir, "skill"))
			}
		case op.aside != "":
			err = os.Rename(op.aside, op.path)
		default:
			err = os.RemoveAll(op.path)
		}
		if err != nil {
			j.stuck = true
			return fmt.Errorf("Cannot restore %s: %w", op.path, err)
		}
		j.ops = j.ops[:len(j.ops)-1]
	}
	return nil
}
func (j *journal) abandon(reason error) error {
	if !j.stuck {
		if err := j.undo(0); err == nil {
			return fmt.Errorf("%w. Installation rolled back.", reason)
		} else {
			reason = fmt.Errorf("%w. Rollback failed: %v", reason, err)
		}
	}
	return fmt.Errorf("%w. Rollback incomplete. Recovery files remain in %s.", reason, j.work)
}
func (j *journal) put(stage, name string) (bool, error) {
	target := filepath.Join(j.skills, name)
	_, err := os.Lstat(target)
	present := err == nil
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	if present {
		dir, err := os.MkdirTemp(j.work, "set-aside-")
		if err != nil {
			return false, err
		}
		aside := filepath.Join(dir, name)
		if err := os.Rename(target, aside); err != nil {
			return false, fmt.Errorf("Cannot move %s aside: %w", target, err)
		}
		j.ops = append(j.ops, operation{path: target, aside: aside})
	}
	if err := os.Rename(filepath.Join(stage, name), target); err != nil {
		return false, fmt.Errorf("Cannot install %s: %w", target, err)
	}
	j.ops = append(j.ops, operation{path: target, placed: true})
	return present, nil
}

type component struct {
	stage  string
	names  []string
	text   *string
	report object
}

func newComponent(stage, kind, spec string) *component {
	return &component{stage: stage, report: object{"kind": kind, "spec": spec, "status": "placed", "commit": nil, "placed": []string{}, "replaced": []string{}, "reason_code": nil, "reason": nil}}
}
func (c *component) skip(code, reason string) {
	c.report["status"] = "skipped"
	c.report["reason_code"] = code
	c.report["reason"] = reason
}
func (j *journal) apply(c *component, texts *[]string) error {
	if c.report["status"] == "skipped" {
		return nil
	}
	for _, name := range c.names {
		path := filepath.Join(j.skills, name)
		info, err := os.Lstat(path)
		if err != nil && !os.IsNotExist(err) {
			c.skip("place_failed", err.Error())
			return nil
		}
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			c.skip("place_failed", "Refusing to replace a symlinked skill: "+path)
			return nil
		}
	}
	start := len(j.ops)
	placed, replaced := []string{}, []string{}
	if c.text != nil {
		placed = append(placed, "instructions")
	}
	for _, name := range c.names {
		existed, err := j.put(c.stage, name)
		if err != nil {
			if rollback := j.undo(start); rollback != nil {
				return rollback
			}
			c.skip("place_failed", err.Error()+". Component rolled back.")
			return nil
		}
		if existed {
			replaced = append(replaced, "skill:"+name)
		} else {
			placed = append(placed, "skill:"+name)
		}
	}
	if c.text != nil {
		*texts = append(*texts, strings.TrimRightFunc(*c.text, unicode.IsSpace))
	}
	c.report["placed"] = placed
	c.report["replaced"] = replaced
	return nil
}

func resolve(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var missing []string
	for {
		resolved, err := filepath.EvalSymlinks(absolute)
		if err == nil {
			slices.Reverse(missing)
			return filepath.Join(append([]string{resolved}, missing...)...), nil
		}
		if !os.IsNotExist(err) || absolute == "/" {
			return "", err
		}
		// EvalSymlinks also returns ENOENT for a dangling link. Treating it
		// as a missing directory would hide an alias of the destination.
		if info, statErr := os.Lstat(absolute); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("Cannot resolve symlink %s: %w", absolute, err)
		} else if statErr != nil && !os.IsNotExist(statErr) {
			return "", statErr
		}
		missing = append(missing, filepath.Base(absolute))
		absolute = filepath.Dir(absolute)
	}
}
func (o options) places() (string, string, error) {
	path, err := filepath.Abs(o.instructions)
	if err != nil {
		return "", "", err
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", "", fmt.Errorf("Instructions file is a symlink: %s", path)
	}
	if path == "/" {
		return "", "", fmt.Errorf("Missing instructions filename: %s", path)
	}
	dir, err := resolve(filepath.Dir(path))
	if err != nil {
		return "", "", err
	}
	path = filepath.Join(dir, filepath.Base(path))
	skills, err := resolve(o.skills)
	if err != nil {
		return "", "", err
	}
	if rel, err := filepath.Rel(skills, path); err == nil && filepath.IsLocal(rel) {
		return "", "", fmt.Errorf("Move the instructions file %s outside the skills directory %s", path, skills)
	}
	return path, skills, nil
}
func (o options) place() error {
	path, skills, err := o.places()
	if err != nil {
		return err
	}
	j := journal{skills: skills}
	if err := j.start(); err != nil {
		return j.abandon(err)
	}
	report, err := j.install(path, o)
	if err != nil {
		return j.abandon(err)
	}
	if err := os.RemoveAll(j.work); err != nil {
		return fmt.Errorf("Cannot remove %s: %w. Installed files are in place. Check for displaced files there.", j.work, err)
	}
	return core.PrintJSON(report, false)
}
func (j *journal) install(path string, o options) (object, error) {
	m := agentsBlock
	learn := "~/.local/state/rkit/learnings"
	if o.agent != "generic" {
		target, err := installers.Require(o.agent)
		if err != nil {
			return nil, err
		}
		m = target.block
		if target.learnings != nil {
			learn = target.learnings()
		}
	}
	var texts []string
	bundled, rules := o.stageBundle(filepath.Join(j.work, "bundled"), learn)
	if err := j.apply(bundled, &texts); err != nil {
		return nil, err
	}
	if bundled.report["status"] != "placed" {
		rules = []string{}
	}
	reports := []object{bundled.report}
	for _, input := range strings.Split(o.components, ",") {
		spec := strings.TrimSpace(input)
		if spec == "" {
			continue
		}
		stage := filepath.Join(j.work, fmt.Sprintf("component-%d", len(reports)))
		c := external(spec, stage, m)
		if err := j.apply(c, &texts); err != nil {
			return nil, err
		}
		reports = append(reports, c.report)
	}
	if o.mode == "autonomous" {
		for _, name := range manifest {
			rel, skill := strings.CutPrefix(name, skillsPrefix)
			if !skill || !strings.HasSuffix(rel, "/SKILL.md") {
				continue
			}
			name := strings.TrimSuffix(rel, "/SKILL.md")
			target := filepath.Join(j.skills, name)
			if _, err := os.Lstat(target); os.IsNotExist(err) {
				continue
			} else if err != nil {
				return nil, err
			}
			if !slices.ContainsFunc(j.ops, func(op operation) bool { return op.placed && op.path == target }) {
				return nil, fmt.Errorf("Interactive skill %s already exists. Choose a separate --skills directory for autonomous mode.", name)
			}
		}
	}
	state := "untouched"
	if len(texts) > 0 {
		var err error
		state, err = j.writeInstructions(path, m, strings.Join(texts, "\n\n"))
		if err != nil {
			return nil, fmt.Errorf("Cannot write instructions to %s: %w", path, err)
		}
	}
	return object{"version": assets.Version, "agent": o.agent, "mode": o.mode, "rules": rules, "instructions": path, "skills": j.skills, "instructions_block": state, "components": reports}, nil
}
func (o options) bundleInstructions() (string, []string) {
	var body strings.Builder
	body.WriteString(instructions(o.mode))
	rules := []string{}

	for _, name := range manifest {
		if rule, ok := strings.CutPrefix(name, "shared/rules/"); ok {
			data := string(bundled(name))
			if applies(data, o.targets) {
				rules = append(rules, rule)
				body.WriteByte('\n')
				body.WriteString(data)
			}
		}
	}
	return body.String(), rules
}

func (o options) stageBundle(stage, learn string) (*component, []string) {
	c := newComponent(stage, "bundled", "bundled")
	body, rules := o.bundleInstructions()
	names := map[string]bool{}
	for _, name := range manifest {
		rel, ok := strings.CutPrefix(name, skillsPrefix)
		if !ok || o.mode == "autonomous" {
			continue
		}
		skill, _, _ := strings.Cut(rel, "/")
		names[skill] = true
		data := bundledSkill(name, learn)
		if err := stageFile(filepath.Join(stage, rel), data, false); err != nil {
			c.skip("place_failed", "Cannot stage bundled skills: "+err.Error())
			return c, nil
		}
	}
	c.names = core.SortedKeys(names)
	c.text = &body
	return c, rules
}
func stageFile(path string, b []byte, executable bool) error {
	if err := os.MkdirAll(filepath.Dir(path), 0777); err != nil {
		return err
	}
	if err := os.WriteFile(path, b, 0666); err != nil {
		return err
	}
	if executable {
		return os.Chmod(path, 0755)
	}
	return nil
}

var dirPattern = regexp.MustCompile(`^(?:\*\*/)?([A-Za-z0-9_-]+(?:/[A-Za-z0-9_-]+)*)/\*\*$`)
var namePattern = regexp.MustCompile(`^\*\*/\*([A-Za-z0-9_-]+)\*$`)

func applies(body string, targets []string) bool {
	raw, ok := strings.CutPrefix(body, "---\npaths:\n")
	if !ok || len(targets) == 0 {
		return true
	}
	lines, _, ok := strings.Cut(raw, "\n---\n")
	if !ok || lines == "" {
		return true
	}
	for _, line := range strings.Split(lines, "\n") {
		if !strings.HasPrefix(line, "  - \"") || !strings.HasSuffix(line, "\"") || len(line) < 6 {
			return true
		}
		pattern := line[5 : len(line)-1]
		var needle string
		if m := dirPattern.FindStringSubmatch(pattern); m != nil {
			needle = "/" + m[1] + "/"
		} else if m := namePattern.FindStringSubmatch(pattern); m != nil {
			needle = m[1]
		} else {
			return true
		}
		for _, target := range targets {
			if strings.Contains("/"+strings.ToLower(target)+"/", strings.ToLower(needle)) {
				return true
			}
		}
	}
	return false
}

func (m marks) positions(text string) ([]int, []int) {
	var starts, ends []int
	pos := 0
	for _, line := range strings.SplitAfter(text, "\n") {
		switch strings.TrimRightFunc(line, unicode.IsSpace) {
		case m.begin:
			starts = append(starts, pos)
		case m.end:
			ends = append(ends, pos+len(line))
		}
		pos += len(line)
	}
	return starts, ends
}
func (j *journal) writeInstructions(path string, m marks, body string) (string, error) {
	text, err := core.ReadText(path)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	begin, end := m.positions(text)
	block := m.wrap(body)
	var state string
	switch {
	case len(begin) == 0 && len(end) == 0:
		text = block + text
		state = "added"
	case len(begin) == 1 && len(end) == 1 && begin[0] < end[0]:
		text = text[:begin[0]] + block + text[end[0]:]
		state = "replaced"
	default:
		return "", errors.New("Expected one matching pair of managed block markers")
	}
	if err := j.mkdir(filepath.Dir(path)); err != nil {
		return "", err
	}
	mode := os.FileMode(0644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	return state, durable(path, []byte(text), mode)
}
