package reconciliation

import "sync"

// WorkerPool runs ingestion jobs with bounded concurrency, preserving order.
type WorkerPool struct{ Workers int }

func RunOrdered[T any](pool WorkerPool, n int, fn func(i int) T) []T {
	if pool.Workers <= 0 {
		pool.Workers = 4
	}
	out := make([]T, n)
	sem := make(chan struct{}, pool.Workers)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i] = fn(i)
		}(i)
	}
	wg.Wait()
	return out
}
