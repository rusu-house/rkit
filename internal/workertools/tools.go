package workertools

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"rkit/internal/args"
	"rkit/internal/core"
	"slices"
	"strings"
	"unicode/utf8"
)

const usage = "worker-tools [--repo OWNER/NAME --gh /path/to/gh] [--docker /path/to/docker --archives /path [--go-mod /path]] [--project /path]"

func tools(argv []string) int {
	if slices.Contains(argv, "--help") || slices.Contains(argv, "-h") {
		fmt.Println(usage)
		return 0
	}
	o, err := parseTools(argv, os.Stderr)
	if err == nil {
		err = o.serve(os.Stdin, os.Stdout)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	return 0
}
func parseTools(argv []string, warnings io.Writer) (offer, error) {
	const paths = "--gh --docker --archives --go-mod --project"
	a, err := args.Parse(argv, "--repo "+paths, "", args.Lenient)
	if err != nil {
		return offer{}, err
	}
	o := offer{a.Get("--repo"), a.Get("--gh"), a.Get("--docker"), a.Get("--archives"), a.Get("--go-mod")}
	if len(a.Pos) != 0 || a.Has("--repo") && !slug.MatchString(o.repo) || a.Has("--gh") != a.Has("--repo") || a.Has("--docker") != a.Has("--archives") || a.Has("--go-mod") && !a.Has("--docker") || !a.Has("--gh") && !a.Has("--docker") {
		return offer{}, errors.New(usage)
	}
	for _, name := range strings.Fields(paths) {
		if a.Has(name) && !filepath.IsAbs(a.Get(name)) {
			return offer{}, errors.New(usage)
		}
	}
	var reach []string
	if a.Has("--project") {
		reach, err = projectSettings(a.Get("--project"))
		if err != nil {
			return offer{}, err
		}
	}
	keep := func(name, path string) string {
		if path != "" && outOfReach(path, reach) != path {
			fmt.Fprintf(warnings, "worker-tools: %s is withheld: the tree's settings open where it is, or a link stands in its way\n", name)
			return ""
		}
		return path
	}
	o.gh = keep("gh_read", o.gh)
	o.docker = keep("container_run", o.docker)
	if o.docker != "" {
		o.cache = keep("the Go module cache", o.cache)
	} else {
		o.cache = ""
	}
	return o, nil
}

func stringsOnly(v any) ([]string, bool) {
	a, ok := v.([]any)
	out := list(v)
	return out, ok && len(out) == len(a)
}
func (o offer) answer(req object) object {
	id, ok := req["id"]
	if !ok {
		return nil
	}
	response := object{"jsonrpc": "2.0", "id": id}
	params := core.Obj(req["params"])
	switch req["method"] {
	case "initialize":
		version := core.Str(params["protocolVersion"])
		if version != "2025-03-26" && version != "2025-06-18" {
			version = "2025-11-25"
		}
		response["result"] = object{"protocolVersion": version, "capabilities": object{"tools": object{}}, "serverInfo": object{"name": "rkit", "version": "1.0.0"}}
	case "ping":
		response["result"] = object{}
	case "tools/list":
		response["result"] = object{"tools": o.tools()}
	case "tools/call":
		var ok bool
		var text string
		args := core.Obj(params["arguments"])
		switch {
		case params["name"] == "gh_read" && o.gh != "":
			ok, text = o.read(args)
		case params["name"] == "container_run" && o.docker != "":
			var err error
			ok, text, err = o.container(args)
			if err != nil {
				text = err.Error()
			}
		default:
			response["error"] = object{"code": -32602, "message": "Unknown tool"}
			return response
		}
		response["result"] = object{"content": []object{{"type": "text", "text": text}}, "isError": !ok}
	default:
		response["error"] = object{"code": -32601, "message": "Method not found"}
	}
	return response
}
func (o offer) serve(input io.Reader, output io.Writer) error {
	reader := bufio.NewReader(input)
	for {
		data, err := reader.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return err
		}
		if !utf8.Valid(data) {
			return errors.New("stream did not contain valid UTF-8")
		}
		if v, e := core.DecodeJSON(data); e == nil {
			if response := o.answer(core.Obj(v)); response != nil {
				b, e := core.EncodeJSON(response, false)
				if e != nil {
					return e
				}
				if _, e = output.Write(b); e != nil {
					return e
				}
			}
		}
		if err == io.EOF {
			return nil
		}
	}
}
