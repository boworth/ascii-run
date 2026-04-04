package daemon

import (
	"encoding/json"
	"fmt"
	"net"

	"github.com/bo/ascii/internal/process"
)

func (d *Daemon) handleAttach(conn net.Conn, name string) {
	defer conn.Close()

	d.mu.Lock()
	p, ok := d.processes[name]
	d.mu.Unlock()
	if !ok {
		writeResponse(conn, Response{OK: false, Error: fmt.Sprintf("unknown process: %s", name)})
		return
	}

	// send OK header so client knows we're streaming
	writeResponse(conn, Response{OK: true, Data: map[string]string{"state": p.GetState().String()}})

	encoder := json.NewEncoder(conn)

	// send backlog
	for _, line := range p.GetLogs() {
		if err := encoder.Encode(logLineToEvent(line)); err != nil {
			return
		}
	}

	// subscribe to new lines
	ch := make(chan process.LogLine, attachSubscriberBufSize)
	unsub := p.Subscribe(func(line process.LogLine) {
		select {
		case ch <- line:
		default:
		}
	})
	defer unsub()

	for {
		select {
		case line := <-ch:
			if err := encoder.Encode(logLineToEvent(line)); err != nil {
				return
			}
		case <-d.quit:
			return
		}
	}
}
