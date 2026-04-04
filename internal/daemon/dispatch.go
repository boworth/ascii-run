package daemon

import (
	"fmt"

	"github.com/bo/ascii/internal/constants"
)

func (d *Daemon) handleRequest(req Request) Response {
	switch req.Cmd {
	case "run":
		return d.cmdRun(req.Name, req.Profile, req.Args, req.Debug)
	case "stop":
		return d.cmdStop(req.Name)
	case "restart":
		return d.cmdRestart(req.Name)
	case "status":
		return d.cmdStatus()
	case "status_one":
		return d.cmdStatusOne(req.Name)
	case "kill_ghost":
		return d.cmdKillGhost(req.PID)
	case "reload":
		return d.cmdReload()
	case "metrics":
		return d.cmdMetrics()
	case "trace_set":
		if len(req.Args) == 0 {
			return Response{OK: false, Error: "missing function name"}
		}
		return d.cmdTraceSet(req.Name, req.Args[0])
	case "trace_list":
		return d.cmdTraceList(req.Name)
	case "trace_clear":
		id := constants.TraceClearAll
		if len(req.Args) > 0 {
			id = req.Args[0]
		}
		return d.cmdTraceClear(req.Name, id)
	default:
		return Response{OK: false, Error: fmt.Sprintf("unknown command: %s", req.Cmd)}
	}
}
