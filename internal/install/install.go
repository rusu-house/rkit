// Package install connects the kit to each agent, and updates or removes it.
package install

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"rkit/internal/agent"
	cli "rkit/internal/args"
	"runtime"
	"slices"
	"strings"
	"unicode"

	assets "rkit"
	"rkit/internal/config"
	"rkit/internal/core"
)

const (
	agentFlag        = "--agent"
	configFlag       = "--config"
	dryFlag          = "--dry-run"
	pluginFlag       = "--with-claude-plugin"
	herdrFlag        = "--with-herdr"
	listFlag         = "--list"
	instructionsFlag = "--instructions"
	skillsFlag       = "--skills"
	modeFlag         = "--mode"
	targetFlag       = "--target"
	componentsFlag   = "--components"
)

var agents = strings.Join(agent.BuiltIn(), ", ")
var Uninstall = cli.Topic{Name: "uninstall", Summary: "Disconnect integrations and keep settings and work records",
	Values:   agentFlag + " " + configFlag,
	Switches: dryFlag + " " + listFlag,
	Notes:    "Agents: configured (default), " + agents + ", all. Use --list to print the selected agents.",
	Example:  "rkit uninstall --dry-run",
}

func setupTopic(name, summary string) cli.Topic {
	return cli.Topic{Name: name, Summary: summary,
		Values:   strings.Join([]string{Uninstall.Values, instructionsFlag, skillsFlag, modeFlag, targetFlag, componentsFlag}, " "),
		Switches: Uninstall.Switches + " " + herdrFlag + " " + pluginFlag,
		Notes: Uninstall.Notes + `
Preview changes with --dry-run. Plugin and Herdr installation are opt-in.

To export instructions and skills, select one agent or generic and provide both paths.
Use a dedicated directory. Existing skills with matching names are replaced.
Export only: --mode interactive|autonomous, repeatable --target FILE and
--components owner/repo[/path][@ref],...
Omit setup switches and --config when exporting.`,
		Example: "rkit " + name + " --dry-run\nrkit " + name + " --agent generic --instructions ./job/AGENTS.md --skills ./job/skills",
	}
}

var Setup = setupTopic("setup", "Install rkit and configure agent integrations")
var Install = setupTopic("install", "Alias for setup")
var Update = cli.Topic{Name: "update", Summary: "Check for or install an update",
	Switches: "--check",
	Notes:    "Use --check to check without installing. For Homebrew, run brew upgrade rkit and then rkit setup.",
	Example:  "rkit update --check",
}

func Run(name string, args []string) int {
	var err error
	status := 2
	switch name {
	case "tui":
		err = runTUI(args)
	case "update":
		err = update(args)
	case "setup", "install", "uninstall":
		opts := options{agent: "configured", remove: name == "uninstall"}
		err = opts.parse(args)
		if err == nil {
			if opts.instructions != "" {
				status = 1
				err = opts.place()
			} else {
				err = opts.install()
			}
		}
	default:
		err = fmt.Errorf("Unknown command: %s", name)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return status
	}
	return 0
}

type options struct {
	agent, instructions, skills, mode, components string
	targets                                       []string
	dry, list, plugin, herdr, remove              bool
}

func (o *options) parse(args []string) error {
	var configs []string
	provided := map[string]bool{}
	for len(args) > 0 {
		a := args[0]
		args = args[1:]
		switch a {
		case dryFlag:
			o.dry = true
		case listFlag:
			o.list = true
		case herdrFlag, pluginFlag:
			if o.remove {
				return fmt.Errorf("Unknown option: %s", a)
			}
			o.herdr = o.herdr || a == herdrFlag
			o.plugin = o.plugin || a == pluginFlag
		case agentFlag, configFlag, instructionsFlag, skillsFlag, componentsFlag, targetFlag, modeFlag:
			if a == modeFlag && provided[a] {
				return errors.New("Specify --mode only once")
			}
			if len(args) == 0 || a != agentFlag && a != configFlag && strings.HasPrefix(args[0], "-") {
				return fmt.Errorf("Missing value for %s", a)
			}
			if a == configFlag {
				configs = append(configs, args[0])
			} else if err := o.set(a, args[0]); err != nil {
				return err
			}
			provided[a] = true
			args = args[1:]
		default:
			name, ok := strings.CutPrefix(a, "--agent=")
			if !ok {
				return fmt.Errorf("Unknown option: %s", a)
			}
			o.agent = name
		}
	}
	if err := o.checkExport(provided, len(configs) > 0); err != nil {
		return err
	}
	o.mode = cmp.Or(o.mode, "interactive")
	return config.SetExplicit(configs)
}

func (o *options) set(flag, val string) error {
	switch flag {
	case agentFlag:
		o.agent = val
	case instructionsFlag:
		o.instructions = val
	case skillsFlag:
		o.skills = val
	case componentsFlag:
		o.components = val
	case modeFlag:
		if val != "interactive" && val != "autonomous" {
			return errors.New("--mode must be interactive or autonomous")
		}
		o.mode = val
	case targetFlag:
		if strings.TrimSpace(val) == "" || strings.ContainsAny(val, "*?[]{}\\:") || strings.IndexFunc(val, unicode.IsControl) >= 0 || !fs.ValidPath(val) || val == "." {
			return errors.New("--target requires a repository-relative file path")
		}
		o.targets = append(o.targets, val)
	}
	return nil
}

// checkExport keeps options that only apply to exported files apart from those
// that change the agents on this machine.
func (o options) checkExport(provided map[string]bool, configured bool) error {
	if !provided[instructionsFlag] && !provided[skillsFlag] {
		for _, k := range []string{targetFlag, modeFlag, componentsFlag} {
			if provided[k] {
				return fmt.Errorf("%s requires --instructions and --skills", k)
			}
		}
		return nil
	}
	switch {
	case o.instructions == "" || o.skills == "":
		return errors.New("Provide both --instructions and --skills")
	case o.remove:
		return errors.New("uninstall does not accept --instructions or --skills")
	case o.dry || o.list || o.plugin || o.herdr || configured:
		return errors.New("--instructions and --skills conflict with --dry-run, --list, --config, --with-herdr and --with-claude-plugin")
	case o.agent == "all" || o.agent == "configured":
		return errors.New("With --instructions and --skills, set --agent to " + agents + " or generic")
	case o.agent == "generic":
		return nil
	}
	return config.Require(o.agent)
}

const skillsPrefix = "shared/skills/"

type installer struct {
	project   projectLayout
	userDir   func(home string) string
	apply     func(installation, *plan) error
	prepare   func(home, share, version string) (func() error, error)
	tracks    func(string) bool
	block     marks
	learnings func() string
}

func tracksSkill(name string) bool { return strings.HasPrefix(name, skillsPrefix) }

var installers = agent.Bindings[installer]{}
var assetRenderers = map[string]func([]byte, string) ([]byte, error){}

// Pin the exact set saved by the previous binary. A release may have added
// another adapter to "all" since the original installation.
func selectedAgents(names []string) ([]string, error) {
	names = slices.Clone(names)
	slices.Sort(names)
	if len(names) == 0 {
		return nil, errors.New("Invalid update targets. Run rkit install again.")
	}
	for i, name := range names {
		if _, err := installers.Require(name); err != nil || i > 0 && names[i-1] == name {
			return nil, errors.New("Invalid update targets. Run rkit install again.")
		}
	}
	return names, nil
}
func prepareUpdates(kinds []string, home, share, version string) ([]func() error, error) {
	var steps []func() error
	for _, kind := range kinds {
		target, err := installers.Require(kind)
		if err != nil {
			return nil, err
		}
		if target.prepare != nil {
			finish, err := target.prepare(home, share, version)
			if err != nil {
				return nil, err
			}
			steps = append(steps, finish)
		}
	}
	return steps, nil
}

func bundled(name string) []byte {
	b, err := assets.Files.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return b
}
func instructions(mode string) string {
	return string(bundled("shared/AGENTS.md")) + "\n" + string(bundled("shared/modes/"+mode+".md"))
}

var manifest = func() []string {
	var names []string
	err := fs.WalkDir(assets.Files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			names = append(names, name)
		}
		return nil
	})
	if err != nil {
		panic(err)
	}
	slices.Sort(names)
	return names
}()

func homeAndShare() (string, string, error) {
	home := os.Getenv("HOME")
	if home == "" {
		return "", "", errors.New("HOME is unset. Set it to an absolute path.")
	}
	if !filepath.IsAbs(home) {
		return "", "", fmt.Errorf("Invalid HOME (%s). Set an absolute path.", home)
	}
	base := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(base) {
		base = filepath.Join(home, ".local/share")
	}
	// The local marketplace records the real path.
	return home, strings.TrimSuffix(base, "/") + "/rkit", nil
}
func (o options) kinds() ([]string, error) {
	// Updates name the agents explicitly. Their settings must still be usable
	// at launch. Keep explicit removal available for broken installations.
	var cfg object
	if !o.remove || o.agent == "configured" {
		var err error
		cfg, err = config.Load()
		if err != nil {
			return nil, err
		}
	}
	switch o.agent {
	case "all":
		return agent.BuiltIn(), nil
	case "configured":
	case "":
		return nil, errors.New("Missing agent. Choose configured, " + strings.Join(agent.BuiltIn(), ", ") + ", or all.")
	default:
		if strings.Contains(o.agent, ",") {
			return selectedAgents(strings.Split(o.agent, ","))
		}
		if config.Require(o.agent) == nil {
			return []string{o.agent}, nil
		}
		return nil, fmt.Errorf("Unsupported agent '%s'. Choose configured, "+strings.Join(agent.BuiltIn(), ", ")+", or all.", o.agent)
	}
	return configuredAgents(cfg)
}

func configuredAgents(cfg object) ([]string, error) {
	selected := map[string]bool{core.Str(config.Orchestrator(cfg)["agent"]): true}
	source, err := core.DecodeJSON(bundled(config.Registry))
	if err != nil {
		return nil, err
	}
	reg := source
	path := filepath.Join(os.Getenv("RKIT_ROOT"), config.Registry)
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		reg, err = core.ReadJSON(path)
		if err != nil {
			return nil, registryError(err)
		}
	}
	active := map[string]bool{}
	for _, role := range core.Obj(core.Obj(source)["roles"]) {
		active[core.Str(core.Obj(role)["profile"])] = true
	}
	for _, profile := range core.SortedKeys(core.Obj(core.Obj(source)["profiles"])) {
		if !active[profile] {
			continue
		}
		seats, err := config.ResolveWith(core.Obj(reg), cfg, path, "", profile, "", "", "")
		if err != nil {
			return nil, registryError(err)
		}
		for _, seat := range seats {
			selected[core.Str(seat["kind"])] = true
		}
	}
	return core.SortedKeys(selected), nil
}
func registryError(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		err = fmt.Errorf("%s: %w", pe.Path, pe.Err)
	}
	return errors.New(strings.TrimSpace(core.Sanitize(err.Error(), 1500)))
}

type installation struct {
	options
	home, share, binary, cfg string
	retired                  map[string]string
}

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
func (o options) install() error {
	return o.installWith("", func(p *plan) error { return p.commit(o.dry) })
}

// A preview uses the same plan as setup, without acquiring a write lock.
// A confirmed installation plans again under that lock.
func (o options) installWith(initial string, commit func(*plan) error) error {
	home, share, err := homeAndShare()
	if err != nil {
		return err
	}
	if err := check(share); err != nil {
		return err
	}
	if err := check(profilePath(share)); err != nil {
		return err
	}
	cfg, err := activeConfig(o.remove)
	if err != nil {
		return err
	}
	kinds, err := o.kinds()
	if err != nil {
		return err
	}
	if !o.remove {
		// The installed command consults this file before the pointer. Never
		// accept a copy that would be silently ignored on the next launch.
		path := filepath.Join(share, "rkit.local.json")
		if fi, err := os.Stat(path); err == nil && fi.Mode().IsRegular() {
			selected, err := os.Stat(cfg)
			if err != nil || !os.SameFile(fi, selected) {
				return fmt.Errorf("Back up and move %s first. It would override the selected settings on launch", path)
			}
		} else if err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if !o.list && !o.remove {
		if err := checkBinary(home); err != nil {
			return err
		}
	}
	if !o.list && !o.dry {
		lock, err := lockShare(share)
		if err != nil {
			return err
		}
		defer lock.Close()
	}
	previous, err := readProfile(share)
	if err != nil {
		return err
	}
	if !o.remove && cfg == "" && previous.config != "" {
		saved, err := config.LoadFile(previous.config)
		if err != nil {
			return err
		}
		if o.agent == "configured" {
			kinds, err = configuredAgents(saved)
			if err != nil {
				return err
			}
		}
	}
	if o.list {
		fmt.Println(strings.Join(kinds, " "))
		return nil
	}
	req := installation{options: o, home: home, share: share, binary: core.InstalledBin(home), cfg: cmp.Or(cfg, previous.config)}
	p := &plan{}
	if initial != "" && req.cfg == "" && len(previous.agents) == 0 {
		if req.cfg, err = initialSettings(p, initial); err != nil {
			return err
		}
	}
	if err := req.plan(p, kinds, previous); err != nil {
		return err
	}
	var after []func() error
	if o.plugin && !o.dry {
		after, err = prepareUpdates(kinds, home, share, assets.Version)
		if err != nil {
			return err
		}
	}
	if o.herdr && !o.dry {
		if err := installHerdr(); err != nil {
			return err
		}
	}
	if err := commit(p); err != nil {
		return err
	}
	for _, finish := range after {
		if err := finish(); err != nil {
			return err
		}
	}
	return nil
}

func activeConfig(remove bool) (string, error) {
	lookup := config.Path
	if remove {
		lookup = config.BeforePointer
	}
	cfg, err := lookup()
	if err != nil || cfg == "" {
		return "", err
	}
	if cfg, err = filepath.EvalSymlinks(cfg); err != nil {
		return "", err
	}
	return filepath.Abs(cfg)
}

func lockShare(share string) (*os.File, error) {
	path := filepath.Join(share, "install.lock")
	if err := check(path); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(share, 0777); err != nil {
		return nil, err
	}
	return core.Lock(path, true)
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
			if saved.pending[kind] == nil {
				saved.pending[kind] = map[string]string{}
			}
			saved.pending[kind][name] = core.Str(values[name])
		}
	}
	return saved, nil
}

// retiredAssets lists files that this version no longer ships.
func retiredAssets(previous []string) ([]string, error) {
	var retired []string
	for _, name := range previous {
		if slices.Contains(manifest, name) || slices.Contains(retired, name) {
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
			if previous.pending[kind] == nil {
				previous.pending[kind] = map[string]string{}
			}
			if _, ok := previous.pending[kind][name]; ok {
				continue
			}
			digest := ""
			if core.IsFile(path) {
				text := source
				if host := agent.Lookup(kind); strings.HasPrefix(name, skillsPrefix) && host.Learnings != nil {
					text = strings.ReplaceAll(text, defaultLearnings, host.Learnings(req.home))
				}
				digest = core.Digest(text)
			}
			previous.pending[kind][name] = digest
		}
	}
	return nil
}

func (req installation) plan(p *plan, kinds []string, previous profile) error {
	retired, err := retiredAssets(previous.assets)
	if err != nil {
		return err
	}
	if err := req.rememberRetired(previous, retired); err != nil {
		return err
	}
	if !req.remove {
		if err := req.copyAssets(p); err != nil {
			return err
		}
	}
	for _, kind := range kinds {
		target, err := installers.Require(kind)
		if err != nil {
			return err
		}
		req.retired = previous.pending[kind]
		if err := target.apply(req, p); err != nil {
			return err
		}
		delete(previous.pending, kind)
		if p.err != nil {
			return p.err
		}
		if req.remove {
			delete(previous.agents, kind)
		} else {
			previous.agents[kind] = true
		}
	}
	if !req.remove && req.cfg != "" {
		p.json(config.Pointer(), object{"config_path": req.cfg}, false)
	}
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
	} else {
		record := object{"agents": core.SortedKeys(previous.agents), "assets": manifest, "config": nil}
		if req.remove {
			record["assets"] = previous.assets
		}
		if req.cfg != "" {
			record["config"] = req.cfg
		}
		p.json(profilePath(req.share), record, false)
	}
	if !req.remove && core.BrewBin() == "" {
		data, err := ownBinary()
		if err != nil {
			return err
		}
		p.write(req.binary, data, 0755, true)
	}
	return p.err
}

func (req installation) copyAssets(p *plan) error {
	for _, name := range manifest {
		data := bundled(name)
		if render := assetRenderers[name]; render != nil {
			var err error
			if data, err = render(data, req.binary); err != nil {
				return err
			}
		}
		p.file(filepath.Join(req.share, name), data)
	}
	return nil
}

func ownBinary() ([]byte, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if runtime.GOOS == "linux" {
		exe = "/proc/self/exe"
	}
	return os.ReadFile(exe)
}

// managedSkills returns the markers of the skills in this version. A marker
// tells an installed skill apart from a personal one with the same name.
func (req installation) managedSkills(p *plan, skills, learn string) (map[string]bool, error) {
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
			return nil, fmt.Errorf("Personal skill already exists: %s", root)
		}
		if !markers[marker] {
			markers[marker] = true
			if err := check(marker); err != nil {
				return nil, err
			}
			if req.remove && core.IsFile(marker) {
				p.retire(root)
			} else if !req.remove && !core.IsFile(marker) {
				p.normal = append(p.normal, change{kind: claimSkill, path: marker})
			}
		}
		if !req.remove {
			p.file(filepath.Join(skills, relative), []byte(strings.ReplaceAll(string(bundled(name)), defaultLearnings, learn)))
		}
	}
	return markers, nil
}
