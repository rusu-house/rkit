package run

import (
	"fmt"
	"sync"
	"testing"
)

func TestUnreadBatchesAndOpenQuestions(t *testing.T) {
	dir := t.TempDir()
	var messages []any
	for i := 0; i < 12; i++ {
		kind := "note"
		if i == 0 {
			kind = "question"
		}
		messages = append(messages, obj{
			"sender": "worker", "kind": kind, "id": fmt.Sprintf("m%d", i),
			"attempt": 1, "assignment_id": "a1",
		})
	}
	s := obj{
		"state": "running", "revision": 3, "attempt": 1, "worker": obj{"assignment_id": "a1"},
		"inbox_messages": messages, "coordinator_seen": obj{"messages": "12"},
	}
	if err := save(dir, s); err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct {
		first       string
		count, more int
	}{{"m0", 10, 2}, {"m10", 2, 0}, {"", 0, 0}} {
		current, err := ReadStatus(dir)
		if err != nil {
			t.Fatal(err)
		}
		n := Inspect(current)
		if n.News != (want.count > 0) || !n.Open || !n.Active || len(n.Questions) != 1 || len(n.Messages) != want.count || n.More != want.more {
			t.Fatalf("unexpected notices: %+v", n)
		}
		if n.News {
			if n.Messages[0]["id"] != want.first {
				t.Fatalf("wrong first message: %+v", n.Messages[0])
			}
			if err := MarkSeen(dir, n.Seen); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestConcurrentWaitReceipts(t *testing.T) {
	dir := t.TempDir()
	if err := save(dir, obj{"state": "blocked", "revision": 11, "stalled": obj{"kind": "unattended", "mark": "s"}}); err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for _, position := range []obj{{"revision": 11, "messages": 2}, {"revision": 10, "messages": 5}, {"stalled": "s"}} {
		group.Add(1)
		go func() {
			defer group.Done()
			if err := MarkSeen(dir, position); err != nil {
				t.Error(err)
			}
		}()
	}
	group.Wait()
	s, err := ReadStatus(dir)
	if err != nil {
		t.Fatal(err)
	}
	seen := object(s["coordinator_seen"])
	if number(seen["revision"], -1) != 11 || number(seen["messages"], -1) != 5 || seen["stalled"] != "s" || s["stalled"] != nil {
		t.Fatalf("lost or regressed a receipt: %v", s)
	}
}
