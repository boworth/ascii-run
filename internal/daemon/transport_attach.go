package daemon

import (
	"encoding/json"
	"net"

	"github.com/bo/ascii/internal/process"
)

func (d *Daemon) handleAttach(conn net.Conn, processName string) {
	defer conn.Close()

	proc, resp, ok := d.processByName(processName)
	if !ok {
		_ = writeResponse(conn, resp)
		return
	}

	// Signal stream start so the client can switch into attach mode.
	if err := writeResponse(conn, Response{OK: true, Data: map[string]string{"state": proc.GetState().String()}}); err != nil {
		return
	}

	encoder := json.NewEncoder(conn)

	// Send buffered logs first.
	for _, line := range proc.GetLogs() {
		if err := encoder.Encode(logLineToEvent(line)); err != nil {
			return
		}
	}

	// Subscribe to live log lines.
	lineStream := make(chan process.LogLine, attachSubscriberBufSize)
	unsubscribe := proc.Subscribe(func(line process.LogLine) {
		select {
		case lineStream <- line:
		default:
			// Drop on backpressure to avoid stalling process log writers.
		}
	})
	defer unsubscribe()

	for {
		select {
		case line := <-lineStream:
			if err := encoder.Encode(logLineToEvent(line)); err != nil {
				return
			}
		case <-d.quit:
			return
		}
	}
}
