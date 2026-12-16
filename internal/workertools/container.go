package workertools

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"rkit/internal/core"
	"strconv"
	"strings"
	"syscall"
	"unicode"
)

type request struct {
	image, archive string
	command        []string
	seconds        int
}

func parseRequest(args object) (request, error) {
	r := request{image: core.Str(args["image"]), archive: core.Str(args["archive"]), seconds: 300}
	if r.image == "" || r.image[0] == '-' || strings.IndexFunc(r.image, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) || c == ',' }) >= 0 {
		return r, errors.New("image names an image already on this machine, such as golang:1.26")
	}
	if !filepath.IsAbs(r.archive) || strings.ContainsRune(r.archive, 0) {
		return r, errors.New("archive is the full path of the tar file you packed")
	}
	command, ok := stringsOnly(args["command"])
	if !ok || len(command) == 0 || command[0] == "" || strings.ContainsRune(strings.Join(command, ""), 0) {
		return r, errors.New("command is the program and its arguments, one item each")
	}
	r.command = command
	if args["timeout_seconds"] != nil {
		n, _ := args["timeout_seconds"].(json.Number)
		seconds, err := n.Int64()
		if err != nil || seconds < 1 || seconds > 840 {
			return r, errors.New("timeout_seconds is 1 to 840")
		}
		r.seconds = int(seconds)
	}
	return r, nil
}

// Verify the opened file itself. The worker may rename directories between
// checks, or leave a hard link to a file outside the archive directory.
func packed(root, path string) (*os.File, error) {
	refused := fmt.Errorf("archive is a file named like tree.tar that you wrote under %s", root)
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, refused
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	real, err := openedPath(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	rel, under := strings.CutPrefix(real, strings.TrimRight(root, "/")+"/")
	if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 || !under || filepath.Ext(rel) != ".tar" || strings.Contains("/"+rel, "/.") {
		f.Close()
		return nil, refused
	}
	return f, nil
}

const label = "rkit.container-run=1"

func (o offer) create(r request, id string) []string {
	args := []string{"create", "--rm", "--init", "--pull=never", "--network=none", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--user=65534:65534", "--pids-limit=1024", "--memory=4g", "--workdir=/", "--env=HOME=/work/home", "--env=GOCACHE=/work/cache/go-build", "--env=GOFLAGS=-buildvcs=false", "--label=" + label}
	for _, proxy := range []string{"HTTP_PROXY", "HTTPS_PROXY", "FTP_PROXY", "ALL_PROXY", "NO_PROXY"} {
		args = append(args, "--env="+proxy+"=", "--env="+strings.ToLower(proxy)+"=")
	}
	args = append(args, "--name="+id)
	if o.cache != "" {
		args = append(args, "--mount=type=bind,src="+o.cache+",dst=/deps/go-mod,readonly", "--env=GOMODCACHE=/deps/go-mod", "--env=GOPROXY=off", "--env=GOTOOLCHAIN=local")
	}
	return append(args, "--entrypoint=sleep", r.image, strconv.Itoa(420+r.seconds))
}

func (o offer) daemon() ([]string, error) {
	env := environment(o.docker, "DOCKER_CONFIG")
	socket := os.Getenv("DOCKER_HOST")
	if !strings.HasPrefix(socket, "unix://") {
		context := environment(o.docker, "DOCKER_CONFIG", "DOCKER_CONTEXT")
		out, err := invoke(o.docker, context, nil, 20, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
		if err != nil {
			return nil, err
		}
		host, err := out.check("docker")
		if err != nil {
			return nil, err
		}
		socket = strings.TrimSpace(host)
	}
	if !strings.HasPrefix(socket, "unix://") {
		return nil, errors.New("container_run uses only a Docker daemon on this machine")
	}
	return append(env, "DOCKER_HOST="+socket), nil
}

func (o offer) container(args object) (bool, string, error) {
	r, err := parseRequest(args)
	if err != nil {
		return false, "", err
	}
	archive, err := packed(o.archives, r.archive)
	if err != nil {
		return false, "", err
	}
	defer archive.Close()
	env, err := o.daemon()
	if err != nil {
		return false, "", err
	}
	step := func(label string, seconds int, in io.Reader, args ...string) (string, error) {
		out, err := invoke(o.docker, env, in, seconds, args...)
		if err != nil {
			return "", err
		}
		text, err := out.check(label)
		return strings.TrimSpace(text), err
	}
	_, _ = step("docker container prune", 20, nil, "container", "prune", "--force", "--filter", "label="+label, "--filter", "until=30m")
	var name [8]byte
	if _, err := rand.Read(name[:]); err != nil {
		return false, "", err
	}
	id := fmt.Sprintf("rkit-run-%x", name)
	defer step("docker rm", 20, nil, "rm", "-fv", id)
	if _, err := step("docker create", 30, nil, o.create(r, id)...); err != nil {
		return false, "", fmt.Errorf("%w\nLocal images only. Ask the coordinator to pull %s if missing.", err, r.image)
	}
	if _, err := step("docker start", 30, nil, "start", id); err != nil {
		return false, "", err
	}
	if _, err := step("docker exec", 30, nil, "exec", "-u", "0", id, "/bin/sh", "-c", "mkdir -p /work && chmod 1777 /work"); err != nil {
		return false, "", err
	}
	if _, err := step("unpacking the archive", 300, archive, "exec", "-i", id, "/bin/sh", "-c", "mkdir -p /work/repo /work/home && cd /work/repo && tar -xf -"); err != nil {
		return false, "", err
	}

	const tail = "tail -c 16000 /work/output"
	const script = `cd /work/repo
( "$@" ) > /work/output 2>&1
code=$?
printf '%s %s\n' "$code" "$(wc -c < /work/output)"
` + tail
	cmd := append([]string{"exec", id, "/bin/sh", "-c", script, "run"}, r.command...)
	out, err := invoke(o.docker, env, nil, r.seconds, cmd...)
	if err != nil {
		partial, _ := step("docker exec", 20, nil, "exec", id, "/bin/sh", "-c", tail)
		return false, fmt.Sprintf("stopped after %d seconds without finishing\n%s", r.seconds, partial), nil
	}
	text, err := out.check("docker exec")
	if err != nil {
		return false, "", err
	}
	head, output, _ := strings.Cut(text, "\n")
	status, count, _ := strings.Cut(head, " ")
	code, err := strconv.ParseInt(status, 10, 32)
	if err != nil {
		return false, "", errors.New("the command's exit status was lost")
	}
	cut := ""
	if n, e := strconv.ParseUint(strings.TrimSpace(count), 10, 64); e == nil && n > 16000 {
		cut = " (the last 16000 bytes of the output follow)"
	}
	return code == 0, fmt.Sprintf("exit %d%s\n%s", code, cut, output), nil
}
