package install

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	assets "rkit"
	"rkit/internal/agent"
	"rkit/internal/core"
)

func execute(cmd *exec.Cmd, message string) error {
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if _, ok := err.(*exec.ExitError); ok {
			return errors.New(message)
		}
		return err
	}
	return nil
}

func gh(args ...string) *exec.Cmd {
	cmd := exec.Command("gh", args...)
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1")
	return cmd
}
func version(text string) ([]uint64, error) {
	bad := errors.New("Invalid release version")
	fields := strings.Split(text, ".")
	if len(fields) != 3 {
		return nil, bad
	}
	nums := make([]uint64, 3)
	for i, s := range fields {
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil || strconv.FormatUint(n, 10) != s {
			return nil, bad
		}
		nums[i] = n
	}
	return nums, nil
}
func releaseAsset() string {
	platform := runtime.GOOS
	if platform == "darwin" {
		platform = "macos"
	}
	arch := runtime.GOARCH
	switch arch {
	case "arm64":
		arch = "aarch64"
	case "amd64":
		arch = "x86_64"
	}
	return "rkit-" + platform + "-" + arch
}
func installRelease(repository, version, agents, config string) error {
	stage, err := stageDir(os.TempDir(), 0700)
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	asset := releaseAsset()
	if err := execute(gh("release", "download", "v"+version, "--repo", repository, "--pattern", asset, "--pattern", asset+".sha256", "--dir", stage), "Release download failed"); err != nil {
		return err
	}
	binary := filepath.Join(stage, asset)
	expected, err := os.ReadFile(binary + ".sha256")
	if err != nil {
		return err
	}
	bytes, err := os.ReadFile(binary)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(expected)) != fmt.Sprintf("%x", sha256.Sum256(bytes)) {
		return errors.New("Downloaded binary checksum mismatch")
	}
	if err := os.Chmod(binary, 0700); err != nil {
		return err
	}
	output, err := exec.Command(binary, "--version").Output()
	if err != nil || string(output) != "rkit "+version+"\n" {
		return errors.New("Downloaded binary version does not match the release tag")
	}
	install := exec.Command(binary, "install", "--agent", agents)
	install.Env = core.EnvWithout(os.Environ(), "RKIT_ROOT", "RKIT_CONFIG")
	if config != "" {
		install.Args = append(install.Args, "--config", config)
	}
	return execute(install, "Install failed. Retry with rkit update.")
}

var validRepo = regexp.MustCompile("^[a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+$")

func update(args []string) error {
	parsed, err := Update.Parse(args)
	if err != nil {
		return err
	}
	if len(parsed.Pos) > 0 {
		return errors.New("Usage: rkit update [--check]")
	}
	checkOnly := parsed.Has("--check")
	if core.BrewBin() != "" {
		fmt.Println("Managed by Homebrew. Run brew upgrade rkit, then rkit setup to refresh integrations.")
		return nil
	}
	repository, err := releaseRepository()
	if err != nil {
		return err
	}
	home, share, err := homeAndShare()
	if err != nil {
		return err
	}
	if err := checkBinary(home); err != nil {
		return err
	}
	first := "Run rkit install --agent " + strings.Join(agent.BuiltIn(), "|") + "|all first."
	if share, err = filepath.EvalSymlinks(share); err != nil {
		return errors.New(first)
	}
	if !checkOnly {
		path := filepath.Join(share, "update.lock")
		if err := check(path); err != nil {
			return err
		}
		lock, err := core.Lock(path, true)
		if err != nil {
			return err
		}
		defer lock.Close()
	}
	saved, err := core.Object(profilePath(share))
	if err != nil {
		return errors.New("No update targets registered. " + first)
	}
	names, err := stringList(saved, "agents")
	if err != nil {
		return err
	}
	names, err = selectedAgents(names)
	if err != nil {
		return err
	}
	expected, upgrade, err := updateVersion(home, repository)
	if err != nil {
		return err
	}
	if checkOnly {
		return nil
	}
	after, err := prepareUpdates(names, home, share, expected)
	if err != nil {
		return err
	}
	if upgrade {
		if err := installRelease(repository, expected, strings.Join(names, ","), core.Str(saved["config"])); err != nil {
			return err
		}
	}
	return finishUpdates(after)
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

func finishUpdates(steps []func() error) error {
	for _, finish := range steps {
		if err := finish(); err != nil {
			return err
		}
	}
	return nil
}

func updateVersion(home, repository string) (version string, upgrade bool, err error) {
	installed, err := installedVersion(home)
	if err != nil {
		return "", false, err
	}
	latest, err := latestVersion(repository)
	if err != nil {
		return "", false, err
	}
	order, err := compareVersions(latest, installed)
	if err != nil {
		return "", false, err
	}
	if order > 0 {
		fmt.Printf("rkit %s → %s\n", installed, latest)
		return latest, true, nil
	}
	fmt.Printf("rkit %s installed (latest stable: %s)\n", installed, latest)
	return installed, false, nil
}

func releaseRepository() (string, error) {
	repo, defined := os.LookupEnv("RKIT_RELEASE_REPO")
	if assets.ReleaseRepo != "" {
		repo = assets.ReleaseRepo
	} else if !defined {
		return "", errors.New("No release source. Install a release or set RKIT_RELEASE_REPO to owner/repo.")
	}
	if !validRepo.MatchString(repo) {
		return "", errors.New("Set RKIT_RELEASE_REPO to owner/repo")
	}
	return "github.com/" + repo, nil
}

func installedVersion(home string) (string, error) {
	output, err := exec.Command(core.InstalledBin(home), "--version").Output()
	version, ok := strings.CutPrefix(strings.TrimSpace(string(output)), "rkit ")
	if err != nil || !ok {
		return "", errors.New("Cannot determine installed binary version")
	}
	return version, nil
}

func latestVersion(repository string) (string, error) {
	data, err := gh("release", "view", "--repo", repository, "--json", "tagName,isPrerelease,isDraft").Output()
	parsed, decodeErr := core.DecodeJSON(data)
	if err != nil || decodeErr != nil {
		return "", errors.New("Cannot check the latest release. Check connectivity and run gh auth status.")
	}
	release := core.Obj(parsed)
	tag, ok := release["tagName"].(string)
	if !ok || release["isPrerelease"] != false || release["isDraft"] != false {
		return "", errors.New("No published stable release found")
	}
	version, ok := strings.CutPrefix(tag, "v")
	if !ok {
		return "", errors.New("Invalid release tag")
	}
	return version, nil
}

func compareVersions(a, b string) (int, error) {
	x, err := version(a)
	if err != nil {
		return 0, err
	}
	y, err := version(b)
	return slices.Compare(x, y), err
}
