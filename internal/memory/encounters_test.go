package memory

import (
	"bytes"
	"encoding/json"
	"maps"
	"rkit/internal/core"
	"slices"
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
	var catalog struct {
		Issues     map[string]string
		Conditions []string
	}
	if err := runMemory([]string{"catalog"}, &out, nil); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out.Bytes(), &catalog); err != nil || !maps.Equal(catalog.Issues, advice) || !slices.Equal(catalog.Conditions, conditions) {
		t.Fatalf("incomplete catalog %s: %v", out.String(), err)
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

func TestTaskReferenceRequiresAnUnambiguousExposure(t *testing.T) {
	task := core.Digest("task")
	ref := "hash:" + task
	s := state{Ledger: []incident{{Issue: "boundary", Task: task}}, Exposures: []exposure{{Issue: "compatibility", Task: task}}}
	if _, err := s.taskID("boundary", ref); err == nil {
		t.Fatal("used another issue's exposure")
	}
	if got, err := s.taskID("compatibility", ref); err != nil || got != task {
		t.Fatal(got, err)
	}

	// A literal task named "hash:..." can predate support for references.
	s.Ledger = append(s.Ledger, incident{Issue: "compatibility", Task: core.Digest(ref)})
	if _, err := s.taskID("compatibility", ref); err == nil {
		t.Fatal("ambiguous task reference")
	}
}
