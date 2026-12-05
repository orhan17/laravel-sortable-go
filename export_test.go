package sortable

import "testing"

// SetChunkSize makes UPDATE statements move at most n rows until the test
// ends.
func SetChunkSize(t testing.TB, n int) {
	old := chunkSize
	chunkSize = n
	t.Cleanup(func() { chunkSize = old })
}
