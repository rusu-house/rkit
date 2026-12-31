package install

import (
	"errors"
	"path/filepath"
	"rkit/internal/agent"
)

var piBlock = marks{"<!-- BEGIN rkit:pi -->", "<!-- END rkit:pi -->"}

func init() {
	installers.Register(agent.Pi, installer{
		project: sharedLayout, userDir: agent.PiHome,
		apply: installation.pi, tracks: tracksSkill, block: piBlock, learnings: func() string { return agent.Lookup(agent.Pi).Learnings("~") }})
}

func (req installation) pi(p *plan) error {
	dir := agent.PiHome(req.home)
	if !filepath.IsAbs(dir) {
		return errors.New("PI_CODING_AGENT_DIR must be absolute")
	}
	// Keep ownership independent of the shared .agents directory: removing
	// one adapter must not retire the other's skills.
	skills := filepath.Join(dir, "skills")
	if err := check(skills); err != nil {
		return err
	}
	learn := agent.Lookup(agent.Pi).Learnings(req.home)
	markers, err := req.managedSkills(p, skills, learn)
	if err != nil {
		return err
	}
	if err := req.retireCodexSkills(p, skills, markers); err != nil {
		return err
	}
	p.block(filepath.Join(dir, "AGENTS.md"), piBlock, instructions("interactive"), req.remove)
	return p.err
}
