package telemetry

import (
	"fmt"
	"runtime"
	"testing"
)

//go:noinline
func atDepth(depth int, run func()) {
	var frame [64]byte
	if depth == 0 {
		run()
		return
	}
	frame[depth%64] = 1
	atDepth(depth-1, run)
	runtime.KeepAlive(&frame)
}

// TestListGPUAdaptersAtAnyStackDepth catches addresses passed to Windows that
// go stale because the stack grows, and so moves, during the call. At some
// depth the growth falls exactly there.
func TestListGPUAdaptersAtAnyStackDepth(t *testing.T) {
	want, err := listGPUAdapters()
	if err != nil {
		t.Skipf("no graphics information here: %v", err)
	}
	for depth := range 400 {
		failed := make(chan string)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					failed <- fmt.Sprint("panic: ", r)
				}
			}()
			atDepth(depth, func() {
				got, err := listGPUAdapters()
				if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
					failed <- fmt.Sprintf("got %v, %v; want %v", got, err, want)
					return
				}
				failed <- ""
			})
		}()
		if problem := <-failed; problem != "" {
			t.Fatalf("depth %d: %s", depth, problem)
		}
	}
}
