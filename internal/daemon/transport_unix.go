package daemon

import (
	"encoding/json"
	"io"
	"net"
)

func (d *Daemon) handleConnection(conn net.Conn) {
	decoder := json.NewDecoder(conn)
	var req Request
	if err := decoder.Decode(&req); err != nil {
		if err != io.EOF {
			_ = writeResponse(conn, Response{OK: false, Error: "invalid request"})
		}
		_ = conn.Close()
		return
	}

	// Attach is long-lived and streams log events after the initial response.
	if req.Cmd == CmdAttach {
		d.handleAttach(conn, req.Name)
		return
	}

	defer conn.Close()
	resp := d.handleRequest(req)
	_ = writeResponse(conn, resp)
}

func writeResponse(conn net.Conn, resp Response) error {
	data, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	if _, err := conn.Write(data); err != nil {
		return err
	}
	_, err = conn.Write([]byte("\n"))
	return err
}
