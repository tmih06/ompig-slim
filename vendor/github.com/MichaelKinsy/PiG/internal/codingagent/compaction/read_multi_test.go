package compaction

import "testing"

func TestAddFileOpRecordsEveryReadPath(t *testing.T) {
	ops := NewFileOps()
	addFileOp("read", map[string]any{"path": []any{"one.txt", "two.txt"}}, &ops)
	for _, path := range []string{"one.txt", "two.txt"} {
		if _, ok := ops.Read[path]; !ok {
			t.Fatalf("read operations = %#v, missing %s", ops.Read, path)
		}
	}
}
