package delivery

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

	assets "ai-harness"
	"ai-harness/internal/adapter"
	"ai-harness/internal/core"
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
func installRelease(repository, tag, agent string, profile object) error {
	stage, err := stageDir(os.TempDir(), 0700)
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	asset := releaseAsset()
	if err := execute(gh("release", "download", tag, "--repo", repository, "--pattern", asset, "--pattern", asset+".sha256", "--dir", stage), "Release download failed"); err != nil {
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
	if err != nil || string(output) != "rkit "+tag[1:]+"\n" {
		return errors.New("Downloaded binary version does not match the release tag")
	}
	install := exec.Command(binary, "install", "--agent", agent)
	install.Env = withoutEnv("AI_HARNESS_ROOT", "AI_HARNESS_CONFIG")
	if path, ok := profile["config"].(string); ok {
		install.Args = append(install.Args, "--config", path)
	}
	return execute(install, "Install failed. Retry with rkit update.")
}

var validRepo = regexp.MustCompile("^[a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+$")

func update(args []string) error {
	checkOnly := slices.Equal(args, []string{Update.Switches})
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Print(Update.Help(args))
		return nil
	}
	if len(args) > 0 && !checkOnly {
		return errors.New("Usage: rkit update [--check]")
	}
	if core.BrewBin() != "" {
		fmt.Println("Managed by Homebrew. Run brew upgrade rkit, then rkit setup to refresh integrations.")
		return nil
	}
	repo, defined := os.LookupEnv("AI_HARNESS_RELEASE_REPO")
	if assets.ReleaseRepo != "" {
		repo = assets.ReleaseRepo
	} else if !defined {
		return errors.New("No release source. Install a release or set AI_HARNESS_RELEASE_REPO to owner/repo.")
	}
	if !validRepo.MatchString(repo) {
		return errors.New("Set AI_HARNESS_RELEASE_REPO to owner/repo")
	}
	repository := "github.com/" + repo
	home, share, err := homeAndShare()
	if err != nil {
		return err
	}
	if err := checkBinary(home); err != nil {
		return err
	}
	share, err = filepath.EvalSymlinks(share)
	first := "Run rkit install --agent " + strings.Join(adapter.Native(), "|") + "|all first."
	if err != nil {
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
	profile, err := core.Object(filepath.Join(share, "install-profile.json"))
	if err != nil {
		return errors.New("No update targets registered. " + first)
	}
	agents, err := stringList(profile["agents"])
	if err != nil {
		return err
	}
	agents, err = selectedAgents(agents)
	if err != nil {
		return err
	}
	agent := strings.Join(agents, ",")
	output, err := exec.Command(core.InstalledBin(home), "--version").Output()
	installed, ok := strings.CutPrefix(strings.TrimSpace(string(output)), "rkit ")
	if err != nil || !ok {
		return errors.New("Cannot determine installed binary version")
	}
	b, err := gh("release", "view", "--repo", repository, "--json", "tagName,isPrerelease,isDraft").Output()
	parsed, decodeErr := core.DecodeJSON(b)
	if err != nil || decodeErr != nil {
		return errors.New("Cannot check the latest release. Check connectivity and run gh auth status.")
	}
	release := obj(parsed)
	tag, ok := release["tagName"].(string)
	if !ok || release["isPrerelease"] != false || release["isDraft"] != false {
		return errors.New("No published stable release found")
	}
	latest, ok := strings.CutPrefix(tag, "v")
	if !ok {
		return errors.New("Invalid release tag")
	}
	next, err := version(latest)
	if err != nil {
		return err
	}
	prev, err := version(installed)
	if err != nil {
		return err
	}
	available := slices.Compare(next, prev) > 0
	expected := installed
	if available {
		expected = latest
		fmt.Printf("rkit %s → %s\n", installed, latest)
	} else {
		fmt.Printf("rkit %s installed (latest stable: %s)\n", installed, latest)
	}
	if checkOnly {
		return nil
	}
	after, err := prepareUpdates(agents, home, share, expected)
	if err != nil {
		return err
	}
	if available {
		if err := installRelease(repository, tag, agent, profile); err != nil {
			return err
		}
	}
	for _, finish := range after {
		if err := finish(); err != nil {
			return err
		}
	}
	return nil
}
