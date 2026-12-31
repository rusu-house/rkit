package core

import (
	"strings"
	"testing"
)

func TestFullObjectID(t *testing.T) {
	for _, size := range []int{40, 64} {
		id := strings.Repeat("a012345f", size/8)
		if !IsFullObjectID(id) {
			t.Errorf("rejected %d-digit object ID", size)
		}
		for _, invalid := range []string{id[:7], id[1:], id + "0", strings.ToUpper(id), "g" + id[1:], id + "\n"} {
			if IsFullObjectID(invalid) {
				t.Errorf("accepted %q as a full object ID", invalid)
			}
		}
	}
}
