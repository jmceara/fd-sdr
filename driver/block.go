package driver

import (
	"sync"
	"sync/atomic"
)

// Block is one chunk of IQ samples handed from a driver to its Sink.
// Blocks come from a Pool; the receiver of a block must call Release when done.
type Block struct {
	Format    Format
	Samples   []byte // interleaved I,Q in Format; len is a multiple of BytesPerSample
	Seq       uint64 // monotonically increasing per stream; gaps mean dropped blocks
	CaptureNs int64  // capture time, Unix nanoseconds
	Center    int64  // centre frequency in Hz at capture time
	Rate      int    // sample rate in samples/s at capture time
	Retuned   bool   // first block after a retune (settling samples, discard)

	pool *Pool
}

// Len returns the number of complex samples in the block.
func (b *Block) Len() int {
	n := b.Format.BytesPerSample()
	if n == 0 {
		return 0
	}
	return len(b.Samples) / n
}

// Release returns the block to its pool. Calling it on a block that did not
// come from a pool is a no-op. The block must not be used afterwards.
func (b *Block) Release() {
	if b == nil || b.pool == nil {
		return
	}
	p := b.pool
	p.pool.Put(b)
}

// Pool recycles Blocks so a driver never allocates per block, and counts the
// blocks lost because the consumer was too slow.
type Pool struct {
	pool    sync.Pool
	size    int
	dropped atomic.Uint64
}

// NewPool creates a pool whose blocks hold blockBytes bytes of samples.
func NewPool(blockBytes int) *Pool {
	p := &Pool{size: blockBytes}
	p.pool.New = func() any {
		return &Block{Samples: make([]byte, blockBytes), pool: p}
	}
	return p
}

// Get returns a block with Samples of the pool's size and every other field reset.
func (p *Pool) Get() *Block {
	b := p.pool.Get().(*Block)
	*b = Block{Samples: b.Samples[:p.size], pool: p}
	return b
}

// Drop releases a block that could not be delivered and counts it as dropped.
func (p *Pool) Drop(b *Block) {
	p.dropped.Add(1)
	b.Release()
}

// Dropped returns how many blocks were dropped since the pool was created.
func (p *Pool) Dropped() uint64 { return p.dropped.Load() }
