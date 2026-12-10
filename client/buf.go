package client

import (
	"bytes"
	"sync"
)

type buf struct {
	bytes.Buffer
	closer func(x any)
}

// Close resets the buffer and returns it to the pool if its capacity does not
// exceed 64KB. Larger buffers are discarded so the garbage collector can reclaim
// the memory instead of retaining oversized allocations in the pool.
func (b *buf) Close() error {
	if b.Cap() <= (64 << 10) {

		b.Reset()

		if b.closer != nil {
			b.closer(b)
		}
	}

	return nil
}

func NewBufPool() *sync.Pool {

	var pool = &sync.Pool{}

	pool.New = func() interface{} {
		return &buf{
			closer: pool.Put,
		}
	}

	return pool
}
