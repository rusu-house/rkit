package worker

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"testing"
	"time"
)

func TestChannel(t *testing.T) {
	run := t.TempDir()
	ch := inbox(run, "assignment")
	input, send := io.Pipe()
	output, write := io.Pipe()
	defer output.Close()
	defer send.Close()
	result := make(chan error, 1)
	go func() { result <- ch.serve(input, write); write.Close() }()
	lines := bufio.NewReader(output)
	if _, err := io.WriteString(send, "{\"id\":1,\"method\":\"initialize\"}\n"); err != nil {
		t.Fatal(err)
	}
	var response message
	line, err := lines.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(line, &response); err != nil || response["result"] == nil {
		t.Fatalf("bad initialize response: %s", line)
	}
	if _, err := io.WriteString(send, "{\"method\":\"notifications/initialized\"}\n"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !ch.ready() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !ch.ready() {
		t.Fatal("channel not ready")
	}
	if err := Observe(run, "assignment", "s", false); err != nil {
		t.Fatal(err)
	}
	if err := Send(run, "assignment", "other", "stale"); err == nil {
		t.Fatal("wrong session accepted")
	}
	delivered := make(chan error, 1)
	go func() { delivered <- Send(run, "assignment", "s", "wake") }()
	line, err = lines.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(line, &response); err != nil || response["method"] != "notifications/claude/channel" {
		t.Fatalf("bad notification: %s", line)
	}
	if err := <-delivered; err != nil {
		t.Fatal(err)
	}
	send.Close()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ch.path("ready")); !os.IsNotExist(err) {
		t.Fatal("ready flag persisted")
	}
}
