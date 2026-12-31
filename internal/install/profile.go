package install

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"rkit/internal/agent"
	"rkit/internal/core"
)

func stringList(data object, key string) ([]string, error) {
	invalid := fmt.Errorf("Invalid installation profile: %s must be a list of strings", key)
	values, ok := data[key].([]any)
	if !ok {
		return nil, invalid
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		s, ok := value.(string)
		if !ok {
			return nil, invalid
		}
		out = append(out, s)
	}
	return out, nil
}

// profile records what the previous installation connected and copied.
type profile struct {
	agents  map[string]bool
	assets  []string
	pending map[string]map[string]string
	config  string
}

func profilePath(share string) string { return filepath.Join(share, "install-profile.json") }

func pendingPath(share string) string { return filepath.Join(share, "pending-retirements.json") }

func readProfile(share string) (profile, error) {
	saved := profile{agents: map[string]bool{}, pending: map[string]map[string]string{}}
	data, err := readObject(profilePath(share))
	if err != nil {
		return saved, err
	}
	if _, ok := data["agents"]; ok {
		names, err := stringList(data, "agents")
		if err != nil {
			return saved, err
		}
		for _, name := range names {
			saved.agents[name] = true
		}
	}
	if data["assets"] != nil {
		if saved.assets, err = stringList(data, "assets"); err != nil {
			return saved, err
		}
	}
	saved.config = core.Str(data["config"])
	pending, err := readObject(pendingPath(share))
	if err != nil {
		return saved, err
	}
	for kind, raw := range pending {
		values := core.Obj(raw)
		if values == nil {
			return saved, errors.New("Invalid retirement record")
		}
		// Validate all paths and ignore any assets reintroduced since then.
		names, err := retiredAssets(core.SortedKeys(values))
		if err != nil {
			return saved, err
		}
		// An older binary can remove an adapter without updating this file.
		if !saved.agents[kind] {
			continue
		}
		for _, name := range names {
			saved.retirements(kind)[name] = core.Str(values[name])
		}
	}
	return saved, nil
}

func (p profile) retirements(kind string) map[string]string {
	if p.pending[kind] == nil {
		p.pending[kind] = map[string]string{}
	}
	return p.pending[kind]
}

// retiredAssets lists files that this version no longer ships.
func retiredAssets(previous []string) ([]string, error) {
	var retired []string
	for _, name := range previous {
		if _, current := slices.BinarySearch(manifest, name); current || slices.Contains(retired, name) {
			continue
		}
		if !fs.ValidPath(name) || (!strings.HasPrefix(name, "shared/") && !strings.HasPrefix(name, "claude/") && !strings.HasPrefix(name, ".claude-plugin/")) {
			return nil, errors.New("Invalid installed asset manifest")
		}
		retired = append(retired, name)
	}
	return retired, nil
}

// An adapter updated separately still needs to recognize the old
// installed copy. Keep its digest outside the plugin's skill tree.
func (req installation) rememberRetired(previous profile, retired []string) error {
	for _, name := range retired {
		path := filepath.Join(req.share, name)
		source, err := old(path)
		if err != nil {
			return err
		}
		for kind := range previous.agents {
			target, err := installers.Require(kind)
			if err != nil {
				return err
			}
			if target.tracks == nil || !target.tracks(name) {
				continue
			}
			pending := previous.retirements(kind)
			if _, ok := pending[name]; ok {
				continue
			}
			digest := ""
			if core.IsFile(path) {
				text := source
				if host := agent.Lookup(kind); tracksSkill(name) && host.Learnings != nil {
					text = skillText(text, host.Learnings(req.home))
				}
				digest = core.Digest(text)
			}
			pending[name] = digest
		}
	}
	return nil
}

func (req installation) saveProfile(p *plan, previous profile, retired []string) {
	// Persist the remaining adapters' digests before deleting any sources.
	// Commit the new manifest only after every deletion succeeds. On an
	// interrupted upgrade, the old manifest still lists the work to retry.
	if len(previous.pending) > 0 {
		p.json(pendingPath(req.share), previous.pending, false)
	} else {
		p.remove(pendingPath(req.share))
	}
	if !req.remove || len(previous.agents) == 0 {
		for _, name := range retired {
			p.remove(filepath.Join(req.share, name))
		}
	}
	if len(previous.agents) == 0 {
		p.remove(profilePath(req.share))
		return
	}
	record := object{"agents": core.SortedKeys(previous.agents), "assets": manifest, "config": nil}
	if req.remove {
		record["assets"] = previous.assets
	}
	if req.cfg != "" {
		record["config"] = req.cfg
	}
	p.json(profilePath(req.share), record, false)
}
