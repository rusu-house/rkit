// Package delivery implements installation, upgrades and interactive launch.
package delivery

import (
	"ai-harness/internal/adapter"
	cli "ai-harness/internal/args"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode"

	assets "ai-harness"
	"ai-harness/internal/config"
	"ai-harness/internal/core"
)

const (
	agentFlag        = "--agent"
	configFlag       = "--config"
	dryFlag          = "--dry-run"
	pluginFlag       = "--with-claude-plugin"
	herdrFlag        = "--with-herdr"
	listFlag         = "--list"
	resumeFlag       = "--resume"
	bindFlag         = "--bind-terminal"
	instructionsFlag = "--instructions"
	skillsFlag       = "--skills"
	modeFlag         = "--mode"
	targetFlag       = "--target"
	componentsFlag   = "--components"
)

var nativeNames = strings.Join(adapter.Native(), ", ")
var Launch = cli.Topic{Name: "launch", Summary: "Start the configured agent (default)", Forward: true,
	Values:   agentFlag + " " + configFlag + " " + resumeFlag,
	Switches: dryFlag + " " + bindFlag,
	Notes:    "Agents: " + nativeNames + ". Use --dry-run to preview the command.\n--bind-terminal requires a local Herdr pane. Arguments after -- go to the agent.",
	Example:  `rkit launch --dry-run -- "Explain this repository"`,
}
var Resume = cli.Topic{Name: "resume", Summary: "Resume an agent conversation by ID", Pos: "ID", Forward: true,
	Values:   agentFlag + " " + configFlag,
	Switches: Launch.Switches,
	Notes:    "Use the conversation ID from your agent. For a work directory use rkit session show DIR.\nAgents: " + nativeNames + ". Pass agent arguments after --.",
	Example:  `rkit resume "$session_id" --dry-run`,
}
var Config = cli.Topic{Name: "config", Summary: "Print active settings as JSON", Pos: "[orchestrator]",
	Notes:   "Use orchestrator to show only the main agent settings.",
	Example: "rkit config orchestrator",
}
var Uninstall = cli.Topic{Name: "uninstall", Summary: "Disconnect integrations and keep settings and work records",
	Values:   agentFlag + " " + configFlag,
	Switches: dryFlag + " " + listFlag,
	Notes:    "Agents: configured (default), " + nativeNames + ", all. Use --list to print the selected agents.",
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
	case "launch":
		status, err = launch(args)
	case "resume":
		if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
			fmt.Print(Resume.Help(args))
			return 0
		}
		return Run("launch", append([]string{resumeFlag}, args...))
	case "config":
		if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
			fmt.Print(Config.Help(args))
			return 0
		}
		if len(args) > 0 && !slices.Equal(args, []string{"orchestrator"}) {
			fmt.Fprintln(os.Stderr, "Usage: rkit config [orchestrator]")
			return 2
		}
		fallthrough
	case "harness-config":
		var cfg object
		cfg, err = config.Load()
		if err == nil {
			if slices.Equal(args, []string{"orchestrator"}) {
				cfg = config.Orchestrator(cfg)
			}
			err = emit(cfg)
		}
	case "update":
		err = update(args)
	case "setup", "install", "uninstall":
		opts := options{agent: "configured", remove: name == "uninstall"}
		err = opts.parse(args)
		if err == nil && !opts.help {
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
	if name == "launch" {
		return status
	}
	return 0
}
func emit(value any) error {
	b, err := core.EncodeJSON(value, false)
	if err == nil {
		_, err = os.Stdout.Write(b)
	}
	return err
}

type options struct {
	agent, instructions, skills, mode, components string
	targets                                       []string
	dry, list, plugin, herdr, remove, help        bool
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
		case herdrFlag:
			if o.remove {
				return fmt.Errorf("Unknown option: %s", a)
			}
			o.herdr = true
		case pluginFlag:
			if o.remove {
				return fmt.Errorf("Unknown option: %s", a)
			}
			o.plugin = true
		case "-h", "--help":
			topic := Setup
			if o.remove {
				topic = Uninstall
			}
			fmt.Print(topic.Help(nil))
			o.help = true
			return nil
		case agentFlag, configFlag, instructionsFlag, skillsFlag, componentsFlag, targetFlag, modeFlag:
			if a == modeFlag && provided[a] {
				return errors.New("Specify --mode only once")
			}
			if len(args) == 0 || a != agentFlag && a != configFlag && strings.HasPrefix(args[0], "-") {
				return fmt.Errorf("Missing value for %s", a)
			}
			val := args[0]
			args = args[1:]
			provided[a] = true
			switch a {
			case agentFlag:
				o.agent = val
			case configFlag:
				configs = append(configs, val)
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
		default:
			if val, ok := strings.CutPrefix(a, "--agent="); ok {
				o.agent = val
			} else {
				return fmt.Errorf("Unknown option: %s", a)
			}
		}
	}
	if provided[instructionsFlag] || provided[skillsFlag] {
		if o.instructions == "" || o.skills == "" {
			return errors.New("Provide both --instructions and --skills")
		}
		if o.remove {
			return errors.New("uninstall does not accept --instructions or --skills")
		}
		if o.dry || o.list || o.plugin || o.herdr || len(configs) > 0 {
			return errors.New("--instructions and --skills conflict with --dry-run, --list, --config, --with-herdr and --with-claude-plugin")
		}
		if o.agent == "all" || o.agent == "configured" {
			return errors.New("With --instructions and --skills, set --agent to " + strings.Join(adapter.Native(), ", ") + " or generic")
		}
		if o.agent != "generic" {
			if err := config.Require(o.agent); err != nil {
				return err
			}
		}
	} else {
		for _, k := range []string{targetFlag, modeFlag, componentsFlag} {
			if provided[k] {
				return fmt.Errorf("%s requires --instructions and --skills", k)
			}
		}
	}
	o.mode = fallback(o.mode, "interactive")
	return config.SetExplicit(configs)
}

const skillsPrefix = "shared/skills/"

type installer struct {
	apply     func(installation, *plan) error
	prepare   func(home, share, version string) (func() error, error)
	block     marks
	learnings func() string
}

var installers = adapter.Bindings[installer]{}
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
	return home, strings.TrimSuffix(base, "/") + "/ai-harness", nil
}
func (o options) kinds() ([]string, error) {
	switch o.agent {
	case "all":
		return adapter.Native(), nil
	case "configured":
	case "":
		return nil, errors.New("Missing agent. Choose configured, " + strings.Join(adapter.Native(), ", ") + ", or all.")
	default:
		if strings.Contains(o.agent, ",") {
			return selectedAgents(strings.Split(o.agent, ","))
		}
		if config.Require(o.agent) == nil {
			return []string{o.agent}, nil
		}
		return nil, fmt.Errorf("Unsupported agent '%s'. Choose configured, "+strings.Join(adapter.Native(), ", ")+", or all.", o.agent)
	}
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	selected := map[string]bool{str(config.Orchestrator(cfg)["agent"]): true}
	source, err := core.DecodeJSON(bundled(config.Registry))
	if err != nil {
		return nil, err
	}
	reg := source
	path := filepath.Join(os.Getenv("AI_HARNESS_ROOT"), config.Registry)
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		reg, err = core.ReadJSON(path)
		if err != nil {
			return nil, registryError(err)
		}
	}
	active := map[string]bool{}
	for _, role := range obj(obj(source)["roles"]) {
		active[str(obj(role)["profile"])] = true
	}
	for _, profile := range keys(obj(obj(source)["profiles"])) {
		if !active[profile] {
			continue
		}
		seats, err := config.ResolveWith(obj(reg), cfg, path, "", profile, "", "", "")
		if err != nil {
			return nil, registryError(err)
		}
		for _, seat := range seats {
			selected[str(seat["kind"])] = true
		}
	}
	return keys(selected), nil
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
	retired                  []string
}

func invalidType(value any, want string) error {
	kind := "number"
	switch v := value.(type) {
	case nil:
		kind = "null"
	case bool:
		kind = fmt.Sprintf("boolean `%t`", v)
	case string:
		kind = fmt.Sprintf("string %q", v)
	case object:
		kind = "map"
	case []any:
		kind = "sequence"
	}
	return fmt.Errorf("invalid type: %s, expected a %s", kind, want)
}

func stringList(v any) ([]string, error) {
	values := array(v)
	if values == nil {
		return nil, invalidType(v, "sequence")
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		s, ok := value.(string)
		if !ok {
			return nil, invalidType(value, "string")
		}
		out = append(out, s)
	}
	return out, nil
}
func (o options) install() error {
	home, share, err := homeAndShare()
	if err != nil {
		return err
	}
	if err := check(share); err != nil {
		return err
	}
	profile := filepath.Join(share, "install-profile.json")
	if err := check(profile); err != nil {
		return err
	}
	cfg, err := config.BeforePointer()
	if err != nil {
		return err
	}
	if cfg != "" {
		if _, err := config.Read(cfg); err != nil {
			return err
		}
		cfg, err = filepath.EvalSymlinks(cfg)
		if err != nil {
			return err
		}
		cfg, err = filepath.Abs(cfg)
		if err != nil {
			return err
		}
	}
	kinds, err := o.kinds()
	if err != nil {
		return err
	}
	if o.list {
		fmt.Println(strings.Join(kinds, " "))
		return nil
	}
	if !o.remove {
		if err := checkBinary(home); err != nil {
			return err
		}
	}
	if !o.dry {
		lockPath := filepath.Join(share, "install.lock")
		if err := check(lockPath); err != nil {
			return err
		}
		if err := os.MkdirAll(share, 0777); err != nil {
			return err
		}
		lock, err := core.Lock(lockPath, true)
		if err != nil {
			return err
		}
		defer lock.Close()
	}
	previous, err := readObject(profile)
	if err != nil {
		return err
	}
	installed := map[string]bool{}
	if v, ok := previous["agents"]; ok {
		names, err := stringList(v)
		if err != nil {
			return err
		}
		for _, agent := range names {
			installed[agent] = true
		}
	}
	cfg = fallback(cfg, str(previous["config"]))
	var oldAssets []string
	if previous["assets"] != nil {
		oldAssets, err = stringList(previous["assets"])
		if err != nil {
			return err
		}
	}
	req := installation{options: o, home: home, share: share, binary: core.InstalledBin(home), cfg: cfg}
	p := &plan{}
	recorded := slices.Clone(manifest)
	for _, name := range append(oldAssets, retiredAssets...) {
		if slices.Contains(manifest, name) || slices.Contains(req.retired, name) {
			continue
		}
		if !fs.ValidPath(name) || (!strings.HasPrefix(name, "shared/") && !strings.HasPrefix(name, "claude/") && !strings.HasPrefix(name, ".claude-plugin/")) {
			return errors.New("Invalid installed asset manifest")
		}
		// A source move does not retire the user's installed skills or rules.
		if rel, ok := strings.CutPrefix(name, "claude/"); ok && slices.Contains(manifest, "shared/"+rel) {
			if installed["codex"] && !slices.Contains(kinds, "codex") && strings.HasPrefix(rel, "rules/") {
				// The previous AGENTS.md still points to this directory.
				recorded = append(recorded, name)
			} else if !o.remove {
				p.remove(filepath.Join(share, name))
			}
			continue
		}
		req.retired = append(req.retired, name)
	}
	var after []func() error
	if o.plugin && !o.dry {
		after, err = prepareUpdates(kinds, home, share, assets.Version)
		if err != nil {
			return err
		}
	}
	if !o.remove {
		for _, name := range manifest {
			data := bundled(name)
			if render := assetRenderers[name]; render != nil {
				data, err = render(data, req.binary)
				if err != nil {
					return err
				}
			}
			p.file(filepath.Join(share, name), data)
		}
	}
	for _, kind := range kinds {
		target, err := installers.Require(kind)
		if err != nil {
			return err
		}
		if err := target.apply(req, p); err != nil {
			return err
		}
		if p.err != nil {
			return p.err
		}
		if o.remove {
			delete(installed, kind)
		} else {
			installed[kind] = true
		}
	}
	if !o.remove {
		for _, path := range req.retired {
			p.remove(filepath.Join(share, path))
		}
		if cfg != "" {
			p.json(config.Pointer(), object{"config_path": cfg}, false)
		}
	}
	if len(installed) == 0 {
		p.remove(profile)
	} else {
		record := object{"agents": keys(installed), "assets": recorded, "config": nil}
		if o.remove {
			record["assets"] = previous["assets"]
		}
		if cfg != "" {
			record["config"] = cfg
		}
		p.json(profile, record, false)
	}
	if !o.remove && core.BrewBin() == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if runtime.GOOS == "linux" {
			exe = "/proc/self/exe"
		}
		data, err := os.ReadFile(exe)
		if err != nil {
			return err
		}
		p.write(req.binary, data, 0755, true)
	}
	if p.err != nil {
		return p.err
	}
	if o.herdr && !o.dry {
		if err := installHerdr(); err != nil {
			return err
		}
	}
	if err := p.commit(o.dry); err != nil {
		return err
	}
	for _, finish := range after {
		if err := finish(); err != nil {
			return err
		}
	}
	return nil
}
