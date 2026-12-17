package memory

import (
	"bytes"
	"encoding/json"
	"rkit/internal/core"
	"testing"
)

func TestCatalogIssue(t *testing.T) {
	var out bytes.Buffer
	for id, hint := range advice {
		out.Reset()
		if err := runMemory([]string{"catalog", "--issue", id}, &out, nil); err != nil || out.String() != hint+"\n" {
			t.Fatal(id, out.String(), err)
		}
	}
	out.Reset()
	if err := runMemory([]string{"catalog", "--issue", "stale-check; other"}, &out, nil); err == nil || out.Len() != 0 {
		t.Fatal("accepted invalid issue")
	}
	if err := runMemory([]string{"catalog"}, &out, nil); err != nil || !json.Valid(out.Bytes()) {
		t.Fatal("missing full catalog", err)
	}
}

func TestLiteralHashTask(t *testing.T) {
	old := core.Digest("hash:task01")
	s := state{Exposures: []exposure{{Issue: "boundary", Task: old}}}
	if got, err := s.taskID("boundary", "hash:task01"); err != nil || got != old {
		t.Fatal(got, err)
	}
	if _, err := s.taskID("boundary", "hash:task02"); err == nil {
		t.Fatal("unknown reference")
	}
}
