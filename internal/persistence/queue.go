package persistence

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/dgraph-io/badger/v4"
)

const taskKeyPrefix = "task:"

// TaskRecord is one persisted pending task returned by ListTasks.
type TaskRecord struct {
	ID   string
	Data []byte
}

// PersistentQueue is a disk-backed FIFO queue for inference requests/results
// Each item is stored as a JSON blob for generality

type PersistentQueue struct {
	db   *badger.DB
	lock sync.Mutex
	seq  uint64 // Monotonically increasing sequence for FIFO
}

func NewPersistentQueue(path string) (*PersistentQueue, error) {
	db, err := badger.Open(badger.DefaultOptions(path).WithLogger(nil))
	if err != nil {
		return nil, err
	}
	return &PersistentQueue{db: db, seq: 0}, nil
}

func (q *PersistentQueue) Enqueue(item interface{}) error {
	q.lock.Lock()
	defer q.lock.Unlock()
	q.seq++
	key := make([]byte, 8)
	for i := 0; i < 8; i++ {
		key[7-i] = byte(q.seq >> (i * 8))
	}
	val, err := json.Marshal(item)
	if err != nil {
		return err
	}
	return q.db.Update(func(txn *badger.Txn) error {
		return txn.Set(key, val)
	})
}

// EnqueueTask stores a pending task under a stable ID. Tasks added with
// EnqueueTask are listed with ListTasks and removed with DeleteTask; the
// WorkerPool acknowledges each completed task so the queue holds only work
// that has not finished yet.
func (q *PersistentQueue) EnqueueTask(id string, item interface{}) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("task id is required")
	}
	q.lock.Lock()
	defer q.lock.Unlock()
	val, err := json.Marshal(item)
	if err != nil {
		return err
	}
	return q.db.Update(func(txn *badger.Txn) error {
		return txn.Set([]byte(taskKeyPrefix+id), val)
	})
}

// ListTasks returns a snapshot of all pending tasks stored with EnqueueTask
// without removing them, so recovery is crash-safe and workers can acknowledge
// tasks only after processing finishes.
func (q *PersistentQueue) ListTasks() ([]TaskRecord, error) {
	q.lock.Lock()
	defer q.lock.Unlock()
	var out []TaskRecord
	err := q.db.View(func(txn *badger.Txn) error {
		it := txn.NewIterator(badger.DefaultIteratorOptions)
		defer it.Close()
		for it.Rewind(); it.Valid(); it.Next() {
			item := it.Item()
			key := string(item.Key())
			if !strings.HasPrefix(key, taskKeyPrefix) {
				continue
			}
			val, err := item.ValueCopy(nil)
			if err != nil {
				return err
			}
			out = append(out, TaskRecord{ID: strings.TrimPrefix(key, taskKeyPrefix), Data: val})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteTask removes a pending task previously stored with EnqueueTask.
// Deleting a missing task is a no-op.
func (q *PersistentQueue) DeleteTask(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("task id is required")
	}
	q.lock.Lock()
	defer q.lock.Unlock()
	return q.db.Update(func(txn *badger.Txn) error {
		return txn.Delete([]byte(taskKeyPrefix + id))
	})
}

func (q *PersistentQueue) Dequeue(out interface{}) error {
	q.lock.Lock()
	defer q.lock.Unlock()
	var valCopy []byte
	err := q.db.Update(func(txn *badger.Txn) error {
		it := txn.NewIterator(badger.DefaultIteratorOptions)
		defer it.Close()
		it.Rewind()
		if !it.Valid() {
			return badger.ErrKeyNotFound
		}
		item := it.Item()
		val, err := item.ValueCopy(nil)
		if err != nil {
			return err
		}
		valCopy = val
		return txn.Delete(item.Key())
	})
	if err != nil {
		return err
	}
	return json.Unmarshal(valCopy, out)
}

func (q *PersistentQueue) Len() (int, error) {
	q.lock.Lock()
	defer q.lock.Unlock()
	count := 0
	err := q.db.View(func(txn *badger.Txn) error {
		it := txn.NewIterator(badger.DefaultIteratorOptions)
		defer it.Close()
		for it.Rewind(); it.Valid(); it.Next() {
			count++
		}
		return nil
	})
	if err != nil {
		return -1, err
	}
	return count, nil
}

func (q *PersistentQueue) Close() error {
	return q.db.Close()
}
