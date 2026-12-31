package persistence

import (
	"os"
	"testing"
)

type testItem struct {
	ID   string
	Data string
}

func TestPersistentQueue_EnqueueDequeue(t *testing.T) {
	_ = os.RemoveAll("./testdata/queue_test")
	queue, err := NewPersistentQueue("./testdata/queue_test")
	if err != nil {
		t.Fatalf("failed to create queue: %v", err)
	}
	defer func() { _ = queue.Close() }()

	item := testItem{ID: "1", Data: "foo"}
	if err := queue.Enqueue(item); err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}

	var out testItem
	if err := queue.Dequeue(&out); err != nil {
		t.Fatalf("dequeue failed: %v", err)
	}
	if out.ID != item.ID || out.Data != item.Data {
		t.Errorf("dequeued item mismatch: got %+v, want %+v", out, item)
	}
}

func TestPersistentQueue_TaskLifecycle(t *testing.T) {
	queue, err := NewPersistentQueue(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = queue.Close() }()

	if err := queue.EnqueueTask("", testItem{ID: "x"}); err == nil {
		t.Fatal("expected empty task id to be rejected")
	}
	if err := queue.EnqueueTask("a", testItem{ID: "1", Data: "one"}); err != nil {
		t.Fatal(err)
	}
	if err := queue.EnqueueTask("b", testItem{ID: "2", Data: "two"}); err != nil {
		t.Fatal(err)
	}
	recs, err := queue.ListTasks()
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 {
		t.Fatalf("expected 2 pending tasks, got %d", len(recs))
	}
	if err := queue.DeleteTask("a"); err != nil {
		t.Fatal(err)
	}
	recs, err = queue.ListTasks()
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].ID != "b" {
		t.Fatalf("unexpected pending tasks after delete: %+v", recs)
	}
	if err := queue.DeleteTask("b"); err != nil {
		t.Fatal(err)
	}
	recs, err = queue.ListTasks()
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 0 {
		t.Fatalf("expected empty queue, got %+v", recs)
	}
}
