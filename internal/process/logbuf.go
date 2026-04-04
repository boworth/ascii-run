package process

const maxLogLines = 1500

// Subscribe registers a callback for new log lines.
// Returns an unsubscribe function — call it when the subscriber disconnects.
func (p *Process) Subscribe(fn func(LogLine)) func() {
	p.mu.Lock()
	p.subID++
	id := p.subID
	p.subscribers[id] = fn
	p.mu.Unlock()

	return func() {
		p.mu.Lock()
		delete(p.subscribers, id)
		p.mu.Unlock()
	}
}

// GetLogs returns a consistent snapshot of the buffered log lines in order.
func (p *Process) GetLogs() []LogLine {
	p.mu.Lock()
	defer p.mu.Unlock()

	out := make([]LogLine, p.logCount)
	for i := 0; i < p.logCount; i++ {
		out[i] = p.logBuf[(p.logHead+i)%maxLogLines]
	}
	return out
}

// AppendStructured adds a structured log entry from the gRPC logger client.
func (p *Process) AppendStructured(line LogLine) {
	line.Structured = true
	p.appendLine(line)
}

// appendSystemLog appends a plain system-stream message to the log buffer.
func (p *Process) appendSystemLog(text string) {
	p.appendLine(LogLine{Stream: "system", Text: text})
}

// appendLine writes a log line into the ring buffer and fans it out to all subscribers.
// It holds the lock only for the buffer write and subscriber snapshot, then
// calls subscribers outside the lock to avoid deadlocks.
func (p *Process) appendLine(line LogLine) {
	p.mu.Lock()

	if p.logCount < maxLogLines {
		p.logBuf[(p.logHead+p.logCount)%maxLogLines] = line
		p.logCount++
	} else {
		// Ring is full — overwrite the oldest entry.
		p.logBuf[p.logHead] = line
		p.logHead = (p.logHead + 1) % maxLogLines
	}

	subscribers := make([]func(LogLine), 0, len(p.subscribers))
	for _, fn := range p.subscribers {
		subscribers = append(subscribers, fn)
	}
	p.mu.Unlock()

	for _, fn := range subscribers {
		fn(line)
	}
}
