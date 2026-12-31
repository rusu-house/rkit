// Package install connects the kit to each agent, and updates or removes it.
package install

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	assets "rkit"
	"rkit/internal/config"
	"rkit/internal/core"
)

type installation struct {
	options
	home, share, binary, cfg string
	retired                  map[string]string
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
	for _, path := range []string{share, profilePath(share)} {
		if err := check(path); err != nil {
			return err
		}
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
		if err := checkOverride(share, cfg); err != nil {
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
		kinds, err = o.restoreTargets(previous.config, kinds)
		if err != nil {
			return err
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
	return req.applyPlan(p, kinds, commit)
}

func (req installation) applyPlan(p *plan, kinds []string, commit func(*plan) error) error {
	if req.dry {
		return commit(p)
	}
	var after []func() error
	if req.plugin {
		var err error
		after, err = prepareUpdates(kinds, req.home, req.share, assets.Version)
		if err != nil {
			return err
		}
	}
	if req.herdr {
		if err := installHerdr(); err != nil {
			return err
		}
	}
	if err := commit(p); err != nil {
		return err
	}
	return finishUpdates(after)
}

// The installed command consults this file before the pointer. Never
// accept a copy that would be silently ignored on the next launch.
func checkOverride(share, cfg string) error {
	path := filepath.Join(share, "rkit.local.json")
	fi, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return nil
	}
	selected, err := os.Stat(cfg)
	if err != nil || !os.SameFile(fi, selected) {
		return fmt.Errorf("Back up and move %s first. It would override the selected settings on launch", path)
	}
	return nil
}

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
	req.saveProfile(p, previous, retired)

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
