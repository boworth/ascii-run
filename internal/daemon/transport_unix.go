package daemon

import (
	"encoding/json"
	"io"
	"net"
)

func (d *Daemon) handleConn(conn net.Conn) {
	decoder := json.NewDecoder(conn)
	var req Request
	if err := decoder.Decode(&req); err != nil {
		if err != io.EOF {
			writeResponse(conn, Response{OK: false, Error: "invalid request"})
		}
		conn.Close()
		return
	}

	// attach is special — long-lived streaming connection
	if req.Cmd == "attach" {
		d.handleAttach(conn, req.Name)
		return
	}

	defer conn.Close()
	resp := d.handleRequest(req)
	writeResponse(conn, resp)
}

func writeResponse(conn net.Conn, resp Response) {
	data, _ := json.Marshal(resp)
	conn.Write(data)
	conn.Write([]byte("\n"))
}
