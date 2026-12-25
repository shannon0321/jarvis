package eval

import "sync"

// Observe rules run beside the work they watch, never in its way: observeWorkers at a time from a queue of
// observeQueued, what comes past that dropped and counted.
const (
	observeWorkers = 2
	observeQueued  = 128
)

type pool struct {
	mu      sync.Mutex
	queue   []func()
	running int
	dropped uint64
	busy    sync.WaitGroup
}

// put queues job; false when the queue is full, with how many were dropped so far.
func (p *pool) put(job func()) (bool, uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.queue) >= observeQueued {
		p.dropped++
		return false, p.dropped
	}
	p.queue = append(p.queue, job)
	p.busy.Add(1)
	if p.running < observeWorkers {
		p.running++
		go p.work()
	}
	return true, p.dropped
}

func (p *pool) work() {
	for {
		p.mu.Lock()
		if len(p.queue) == 0 {
			p.running--
			p.mu.Unlock()
			return
		}
		job := p.queue[0]
		p.queue[0], p.queue = nil, p.queue[1:]
		p.mu.Unlock()
		job()
		p.busy.Done()
	}
}

// Dropped is how many observe runs found the queue full.
func (e *Engine) Dropped() uint64 {
	e.watch.mu.Lock()
	defer e.watch.mu.Unlock()
	return e.watch.dropped
}
