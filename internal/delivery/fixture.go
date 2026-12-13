//go:build rkit_test

package delivery

import (
	"path/filepath"
	"rkit/internal/adapter"
)

func init() {
	installers.Register(adapter.Fake, installer{
		block: marks{"<!-- BEGIN fake -->", "<!-- END fake -->"},
		apply: func(req installation, p *plan) error {
			path := filepath.Join(req.home, ".fake/AGENTS.md")
			if req.remove {
				p.remove(path)
			} else {
				p.file(path, []byte(instructions("interactive")))
			}
			return p.err
		},
	})
}
