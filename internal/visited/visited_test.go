package visited

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

func TestAddIfNewConcurrent(t *testing.T) {
	const attempts = 100
	set := New(attempts)
	var wg sync.WaitGroup
	var accepted atomic.Int32
	start := make(chan struct{})
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if set.AddIfNew("https://example.com/page") {
				accepted.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if accepted.Load() != 1 || set.Len() != 1 {
		t.Fatalf("accepted=%d reserved=%d, want 1 each", accepted.Load(), set.Len())
	}
	t.Logf("attempts=%d accepted=%d duplicates=%d", attempts, accepted.Load(), attempts-int(accepted.Load()))
}

func TestConcurrentPageLimit(t *testing.T) {
	const limit = 10
	set := New(limit)
	var wg sync.WaitGroup
	var accepted atomic.Int32
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if set.AddIfNew(fmt.Sprintf("https://example.com/%d", i)) {
				accepted.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if accepted.Load() != limit || set.Len() != limit {
		t.Fatalf("accepted=%d reserved=%d, want %d each", accepted.Load(), set.Len(), limit)
	}
}
