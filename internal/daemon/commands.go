package daemon

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"

	"github.com/bo/ascii/internal/config"
	"github.com/bo/ascii/internal/constants"
	"github.com/bo/ascii/internal/process"
	"github.com/bo/ascii/internal/store"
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

func (d *Daemon) cmdRun(name string, profile string, extraArgs []string, debug bool) Response {
	d.mu.Lock()
	p, ok := d.processes[name]
	d.mu.Unlock()
	if !ok {
		return Response{OK: false, Error: fmt.Sprintf("unknown process: %s", name)}
	}

	// validate profile exists if specified
	if profile != "" && profile != "--" {
		if _, ok := p.Config.Args[profile]; !ok {
			available := make([]string, 0, len(p.Config.Args))
			for k := range p.Config.Args {
				available = append(available, k)
			}
			if len(available) == 0 {
				return Response{OK: false, Error: fmt.Sprintf("no arg profiles configured for %s", name)}
			}
			return Response{OK: false, Error: fmt.Sprintf("unknown arg profile %q for %s. Available: %v", profile, name, available)}
		}
	}

	// resolve the run command with profile/args
	p.SetRunCmd(p.Config.ResolveRunCmd(profile, extraArgs))

	// ghost detection
	ghostPID, _ := process.FindGhostPID(p.Config)
	if ghostPID > 0 {
		return Response{
			OK:    false,
			Error: fmt.Sprintf("found existing process (pid %d) that may be a prior instance of %s. Use 'ascii kill-ghost %s' or stop it manually.", ghostPID, name, name),
			Data:  map[string]int{"ghost_pid": ghostPID},
		}
	}

	// build
	if err := p.Build(); err != nil {
		return Response{OK: false, Error: err.Error()}
	}

	// start
	var startErr error
	if debug {
		startErr = p.StartDebug()
	} else {
		startErr = p.Start()
	}
	if startErr != nil {
		return Response{OK: false, Error: startErr.Error()}
	}

	gitCommit, gitBranch, gitDirty := gitContextForPath(p.Config.Path)

	pid := p.GetPID()
	runID := newRunID(name)
	d.mu.Lock()
	d.pidIndex[pid] = p
	d.runIDs[name] = runID
	d.mu.Unlock()

	if d.ingestor != nil {
		if err := d.ingestor.BeginRun(store.RunMeta{
			RunID:       runID,
			ProcessName: name,
			StartedAt:   time.Now(),
			Status:      constants.RunStatusRunning,
			GitCommit:   gitCommit,
			GitBranch:   gitBranch,
			GitDirty:    gitDirty,
		}); err != nil {
			_ = p.Stop()
			d.mu.Lock()
			delete(d.pidIndex, pid)
			delete(d.runIDs, name)
			d.mu.Unlock()
			return Response{OK: false, Error: fmt.Sprintf("failed to initialize run store: %v", err)}
		}
	}

	return Response{OK: true, Data: map[string]interface{}{"pid": pid, "run_id": runID}}
}

func (d *Daemon) cmdStop(name string) Response {
	d.mu.Lock()
	p, ok := d.processes[name]
	d.mu.Unlock()
	if !ok {
		return Response{OK: false, Error: fmt.Sprintf("unknown process: %s", name)}
	}

	pid := p.GetPID()
	if err := p.Stop(); err != nil {
		return Response{OK: false, Error: err.Error()}
	}

	var runID string
	d.mu.Lock()
	delete(d.pidIndex, pid)
	runID = d.runIDs[name]
	delete(d.runIDs, name)
	d.mu.Unlock()

	if d.ingestor != nil && runID != "" {
		if err := d.ingestor.EndRun(store.RunMeta{
			RunID:       runID,
			ProcessName: name,
			EndedAt:     time.Now(),
			Status:      constants.RunStatusStopped,
		}); err != nil {
			return Response{OK: false, Error: fmt.Sprintf("process stopped but failed to finalize run store: %v", err)}
		}
	}

	return Response{OK: true}
}

func (d *Daemon) cmdRestart(name string) Response {
	d.mu.Lock()
	p, ok := d.processes[name]
	d.mu.Unlock()
	if !ok {
		return Response{OK: false, Error: fmt.Sprintf("unknown process: %s", name)}
	}

	oldPID := p.GetPID()

	d.mu.Lock()
	oldRunID := d.runIDs[name]
	d.mu.Unlock()

	if err := p.Restart(); err != nil {
		return Response{OK: false, Error: err.Error()}
	}

	// end the old run before starting a new one
	if d.ingestor != nil && oldRunID != "" {
		_ = d.ingestor.EndRun(store.RunMeta{
			RunID:       oldRunID,
			ProcessName: name,
			EndedAt:     time.Now(),
			Status:      constants.RunStatusStopped,
		})
	}

	gitCommit, gitBranch, gitDirty := gitContextForPath(p.Config.Path)

	newPID := p.GetPID()
	runID := newRunID(name)
	d.mu.Lock()
	if oldPID > 0 {
		delete(d.pidIndex, oldPID)
	}
	d.pidIndex[newPID] = p
	d.runIDs[name] = runID
	d.mu.Unlock()

	if d.ingestor != nil {
		if err := d.ingestor.BeginRun(store.RunMeta{
			RunID:       runID,
			ProcessName: name,
			StartedAt:   time.Now(),
			Status:      constants.RunStatusRunning,
			GitCommit:   gitCommit,
			GitBranch:   gitBranch,
			GitDirty:    gitDirty,
		}); err != nil {
			_ = p.Stop()
			curPID := p.GetPID()
			d.mu.Lock()
			delete(d.pidIndex, curPID)
			delete(d.runIDs, name)
			d.mu.Unlock()
			return Response{OK: false, Error: fmt.Sprintf("failed to initialize run store after restart: %v", err)}
		}
	}

	return Response{OK: true, Data: map[string]interface{}{"pid": newPID, "run_id": runID}}
}

func (d *Daemon) cmdStatus() Response {
	d.mu.Lock()
	procs := make([]*process.Process, 0, len(d.processes))
	for _, p := range d.processes {
		procs = append(procs, p)
	}
	d.mu.Unlock()

	infos := make([]ProcessInfo, 0, len(procs))
	for _, p := range procs {
		snap := p.Info()
		info := ProcessInfo{
			Name:     snap.Name,
			State:    snap.State.String(),
			PID:      snap.PID,
			Lang:     snap.Lang,
			ExitCode: snap.ExitCode,
			Restarts: snap.Restarts,
		}
		if !snap.StartedAt.IsZero() {
			info.StartedAt = snap.StartedAt.Format(constants.TimeFormatHMS)
		}
		infos = append(infos, info)
	}

	return Response{OK: true, Data: infos}
}

func (d *Daemon) cmdStatusOne(name string) Response {
	d.mu.Lock()
	p, ok := d.processes[name]
	d.mu.Unlock()
	if !ok {
		return Response{OK: false, Error: fmt.Sprintf("unknown process: %s", name)}
	}

	snap := p.Info()
	info := ProcessInfo{
		Name:     snap.Name,
		State:    snap.State.String(),
		PID:      snap.PID,
		Lang:     snap.Lang,
		ExitCode: snap.ExitCode,
		Restarts: snap.Restarts,
	}
	if !snap.StartedAt.IsZero() {
		info.StartedAt = snap.StartedAt.Format(constants.TimeFormatHMS)
	}

	return Response{OK: true, Data: info}
}

func (d *Daemon) cmdKillGhost(pid int) Response {
	if pid <= 0 {
		return Response{OK: false, Error: "invalid pid"}
	}
	if err := process.KillPID(pid); err != nil {
		return Response{OK: false, Error: fmt.Sprintf("failed to kill pid %d: %v", pid, err)}
	}
	return Response{OK: true}
}

func (d *Daemon) cmdReload() Response {
	cfg, err := config.Load(d.cfgPath)
	if err != nil {
		return Response{OK: false, Error: fmt.Sprintf("reload failed: %v", err)}
	}

	d.mu.Lock()
	d.cfg = cfg
	// add new processes, keep existing ones
	for name, pcfg := range cfg.Processes {
		if _, exists := d.processes[name]; !exists {
			d.processes[name] = process.New(name, pcfg)
		} else {
			// update config for existing process (only if stopped)
			if d.processes[name].GetState() == process.StateStopped {
				d.processes[name].Config = pcfg
			}
		}
	}
	// refresh PID index for currently running processes
	d.pidIndex = make(map[int]*process.Process)
	for _, p := range d.processes {
		snap := p.Info()
		if snap.PID > 0 && snap.State == process.StateRunning {
			d.pidIndex[snap.PID] = p
		}
	}
	for name := range d.runIDs {
		if _, exists := d.processes[name]; !exists {
			delete(d.runIDs, name)
		}
	}
	d.mu.Unlock()

	return Response{OK: true}
}

func (d *Daemon) cmdMetrics() Response {
	metrics := map[string]interface{}{
		"route": map[string]int64{
			"received": d.routeReceived.Load(),
			"routed":   d.routeRouted.Load(),
			"unknown":  d.routeUnknown.Load(),
		},
	}

	if d.ingestor != nil {
		metrics["worker"] = d.ingestor.Stats()
	}
	if d.dbSink != nil {
		metrics["duckdb"] = d.dbSink.Stats()
	}

	return Response{OK: true, Data: metrics}
}

func (d *Daemon) cmdTraceSet(name, funcName string) Response {
	d.mu.Lock()
	p, ok := d.processes[name]
	d.mu.Unlock()
	if !ok {
		return Response{OK: false, Error: fmt.Sprintf("unknown process: %s", name)}
	}
	if !p.IsDebugMode() {
		return Response{OK: false, Error: fmt.Sprintf("process %s is not in debug mode (use: ascii run --debug %s)", name, name)}
	}
	dc := p.DelveClient()
	if dc == nil {
		return Response{OK: false, Error: "delve client not available"}
	}
	tp, err := dc.SetTracepoint(funcName)
	if err != nil {
		return Response{OK: false, Error: err.Error()}
	}
	return Response{OK: true, Data: map[string]interface{}{"id": tp.ID, "func": tp.FuncName}}
}

func (d *Daemon) cmdTraceList(name string) Response {
	d.mu.Lock()
	p, ok := d.processes[name]
	d.mu.Unlock()
	if !ok {
		return Response{OK: false, Error: fmt.Sprintf("unknown process: %s", name)}
	}
	if !p.IsDebugMode() {
		return Response{OK: false, Error: fmt.Sprintf("process %s is not in debug mode", name)}
	}
	dc := p.DelveClient()
	if dc == nil {
		return Response{OK: false, Error: "delve client not available"}
	}
	tps, err := dc.ListTracepoints()
	if err != nil {
		return Response{OK: false, Error: err.Error()}
	}
	var list []map[string]interface{}
	for _, tp := range tps {
		list = append(list, map[string]interface{}{
			"id":        tp.ID,
			"func":      tp.FuncName,
			"hit_count": tp.HitCount,
		})
	}
	return Response{OK: true, Data: list}
}

func (d *Daemon) cmdTraceClear(name, idStr string) Response {
	d.mu.Lock()
	p, ok := d.processes[name]
	d.mu.Unlock()
	if !ok {
		return Response{OK: false, Error: fmt.Sprintf("unknown process: %s", name)}
	}
	if !p.IsDebugMode() {
		return Response{OK: false, Error: fmt.Sprintf("process %s is not in debug mode", name)}
	}
	dc := p.DelveClient()
	if dc == nil {
		return Response{OK: false, Error: "delve client not available"}
	}

	id := -1 // clear all
	if idStr != constants.TraceClearAll {
		var err error
		id, err = strconv.Atoi(idStr)
		if err != nil {
			return Response{OK: false, Error: fmt.Sprintf("invalid tracepoint id: %s", idStr)}
		}
	}

	if err := dc.ClearTracepoint(id); err != nil {
		return Response{OK: false, Error: err.Error()}
	}
	return Response{OK: true}
}
