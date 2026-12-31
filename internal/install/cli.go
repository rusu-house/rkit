package install

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"unicode"

	"rkit/internal/agent"
	cli "rkit/internal/args"
	"rkit/internal/config"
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

var agentNames = strings.Join(agent.BuiltIn(), ", ")
var Uninstall = cli.Topic{Name: "uninstall", Summary: "Disconnect integrations and keep settings and work records",
	Values:   agentFlag + " " + configFlag,
	Switches: dryFlag + " " + listFlag,
	Notes:    "Agents: configured (default), " + agentNames + ", all. Use --list to print the selected agents.",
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
		if err = opts.parse(args); err != nil {
			break
		}
		if opts.instructions != "" {
			status = 1
			err = opts.place()
		} else {
			err = opts.install()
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
	if err := o.checkExport(provided); err != nil {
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
func (o options) checkExport(provided map[string]bool) error {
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
	case o.dry || o.list || o.plugin || o.herdr || provided[configFlag]:
		return errors.New("--instructions and --skills conflict with --dry-run, --list, --config, --with-herdr and --with-claude-plugin")
	case o.agent == "all" || o.agent == "configured":
		return errors.New("With --instructions and --skills, set --agent to " + agentNames + " or generic")
	case o.agent == "generic":
		return nil
	}
	return config.Require(o.agent)
}
