package review

import (
	"fmt"
	"os"
	"rkit/internal/core"
)

func fingerprint(argv []string) int {
	topic, _ := ReviewCLI.Child("fingerprint")
	a, err := topic.Parse(argv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if len(a.Pos) > 0 {
		fmt.Fprintln(os.Stderr, "Unexpected positional arguments")
		return 1
	}
	sum, err := core.WorktreeFingerprint(a.Default("--cwd", "."))
	if err != nil {
		fmt.Fprintln(os.Stderr, "Review failed:", err)
		return 1
	}
	if a.Has("--expect") && a.Get("--expect") != sum {
		fmt.Fprintln(os.Stderr, "Review target changed. Review the new diff.")
		return 1
	}
	fmt.Println(sum)
	return 0
}
