package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"rkit/internal/config"
	"rkit/internal/core"
)

const skillsPrefix = "shared/skills/"

func tracksSkill(name string) bool { return strings.HasPrefix(name, skillsPrefix) }

// Retirements compare the installed text, including the agent's learnings path.
func skillText(source, learn string) string {
	return strings.ReplaceAll(source, defaultLearnings, learn)
}

func bundledSkill(name, learn string) []byte {
	return []byte(skillText(string(bundled(name)), learn))
}

// Only directories with a marker belong to rkit. Personal skills can have
// the same name and must survive both upgrades and uninstalls.
func (req installation) syncSkills(p *plan, skills, learn string) error {
	markers := map[string]bool{}
	for _, name := range manifest {
		relative, ok := strings.CutPrefix(name, skillsPrefix)
		if !ok {
			continue
		}
		skill, _, _ := strings.Cut(relative, "/")
		root := filepath.Join(skills, skill)
		marker := filepath.Join(root, config.Marker)
		if exists(root) && !core.IsFile(marker) {
			if req.remove {
				continue
			}
			return fmt.Errorf("Personal skill already exists: %s", root)
		}
		if !markers[marker] {
			markers[marker] = true
			if err := check(marker); err != nil {
				return err
			}
			if req.remove && core.IsFile(marker) {
				p.retire(root)
			} else if !req.remove && !core.IsFile(marker) {
				p.normal = append(p.normal, change{kind: claimSkill, path: marker})
			}
		}
		if !req.remove {
			p.file(filepath.Join(skills, relative), bundledSkill(name, learn))
		}
	}
	return req.retireSkills(p, skills, markers)
}

func (req installation) retireSkills(p *plan, skills string, current map[string]bool) error {
	archived := map[string]bool{}
	for _, name := range core.SortedKeys(req.retired) {
		relative, ok := strings.CutPrefix(name, skillsPrefix)
		if !ok {
			continue
		}
		skill, remaining, ok := strings.Cut(relative, "/")
		if !ok || remaining == "" {
			return errors.New("Invalid installed asset manifest")
		}
		root := filepath.Join(skills, skill)
		marker := filepath.Join(root, config.Marker)
		if _, err := os.Lstat(marker); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		if err := check(marker); err != nil {
			return err
		}
		switch {
		case !core.IsFile(marker):
		case current[marker]:
			if req.remove {
				continue
			}
			if err := req.dropSkillFile(p, filepath.Join(skills, relative), name); err != nil {
				return err
			}
		case !archived[root]:
			p.retire(root)
			archived[root] = true
		}
	}
	return nil
}

// dropSkillFile keeps a file that was edited after installation.
func (req installation) dropSkillFile(p *plan, target, name string) error {
	if !core.IsFile(target) {
		return nil
	}
	current, err := old(target)
	if err != nil {
		return err
	}
	if core.Digest(current) == req.retired[name] {
		p.remove(target)
	}
	return nil
}
