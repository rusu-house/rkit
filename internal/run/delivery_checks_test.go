package run

import (
	"os"
	"path/filepath"
	"rkit/internal/core"
	"strings"
	"testing"
)

func TestDeliveryChecks(t *testing.T) {
	const required = ".rkit/verification.json on origin/main"
	const saved = "git config rkit.check"
	for _, tc := range []struct {
		name, policy   string
		flags, config  []string
		want, rejected string
	}{
		{name: "nothing", policy: `{"mode":"off"}`, rejected: "No checks configured"},
		{name: "observe is not required", policy: `{"mode":"observe","checks":["make lint"]}`, rejected: "No checks configured"},
		{name: "required", policy: `{"mode":"enforce","checks":["make lint","make test"]}`, want: "make lint|" + required + ";make test|" + required},
		{name: "required and flag", policy: `{"mode":"enforce","checks":["make lint"]}`, flags: []string{"make test"}, want: "make lint|" + required + ";make test|--check"},
		{name: "same command once", policy: `{"mode":"enforce","checks":["make test"]}`, flags: []string{"make 'test'"}, want: "make test|" + required},
		{name: "saved", policy: `{"mode":"off"}`, config: []string{"make verify", "make e2e"}, want: "make verify|" + saved + ";make e2e|" + saved},
		{name: "flag replaces saved", policy: `{"mode":"off"}`, flags: []string{"make test"}, config: []string{"make verify"}, want: "make test|--check"},
		{name: "required and saved", policy: `{"mode":"enforce","checks":["make lint"]}`, config: []string{"make verify"}, want: "make lint|" + required + ";make verify|" + saved},
		{name: "broken saved", policy: `{"mode":"enforce","checks":["make lint"]}`, config: []string{"make 'verify"}, rejected: "Invalid " + saved},
		{name: "empty saved", policy: `{"mode":"enforce","checks":["make lint"]}`, config: []string{""}, rejected: "Invalid " + saved},
	} {
		t.Run(tc.name, func(t *testing.T) {
			work := stopChecksRepo(t, tc.policy)
			for _, command := range tc.config {
				if _, err := core.GitOutput(work, "config", "--add", "rkit.check", command); err != nil {
					t.Fatal(err)
				}
			}
			checks, err := DeliveryChecks(work, tc.flags)
			if tc.rejected != "" {
				if err == nil || !strings.Contains(err.Error(), tc.rejected) || len(checks) != 0 {
					t.Fatal(checks, err)
				}
				return
			}
			var got []string
			for _, c := range checks {
				got = append(got, c.Command+"|"+c.Source)
			}
			if err != nil || strings.Join(got, ";") != tc.want {
				t.Fatal(got, err)
			}
		})
	}
}

func TestDeliveryChecksIgnoreTaskBranch(t *testing.T) {
	work := stopChecksRepo(t, `{"mode":"enforce","checks":["make lint"],"inputs":[".rkit/verification.json"]}`)
	if err := RequiredInputs(work); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, verificationFile), []byte(`{"mode":"off"}`), 0600); err != nil {
		t.Fatal(err)
	}
	checks, err := DeliveryChecks(work, []string{"make test"})
	if err != nil || len(checks) != 2 || checks[0].Command != "make lint" {
		t.Fatal(checks, err)
	}
	if err := RequiredInputs(work); err == nil || !strings.Contains(err.Error(), verificationFile) {
		t.Fatal(err)
	}
}
