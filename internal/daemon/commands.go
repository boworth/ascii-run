package daemon

import (
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/bo/ascii/internal/config"
	"github.com/bo/ascii/internal/constants"
	"github.com/bo/ascii/internal/process"
	querysvc "github.com/bo/ascii/internal/query"
	"github.com/bo/ascii/internal/store"
)

func (d *Daemon) handleRequest(req Request) Response {
	switch req.Cmd {
	case CmdRun:
		return d.cmdRun(req.Name, req.Profile, req.Args, req.Debug)
	case CmdStop:
		return d.cmdStop(req.Name)
	case CmdRestart:
		return d.cmdRestart(req.Name)
	case CmdStatus:
		return d.cmdStatus()
	case CmdStatusOne:
		return d.cmdStatusOne(req.Name)
	case CmdKillGhost:
		return d.cmdKillGhost(req.PID)
	case CmdReload:
		return d.cmdReload()
	case CmdMetrics:
		return d.cmdMetrics()
	case CmdTraceSet:
		if len(req.Args) == 0 {
			return Response{OK: false, Error: "missing function name"}
		}
		return d.cmdTraceSet(req.Name, req.Args[0])
	case CmdTraceList:
		return d.cmdTraceList(req.Name)
	case CmdTraceClear:
		tracepointID := constants.TraceClearAll
		if len(req.Args) > 0 {
			tracepointID = req.Args[0]
		}
		return d.cmdTraceClear(req.Name, tracepointID)
	case CmdLogs:
		return d.cmdLogsQuery(req)
	case CmdProfile:
		return d.cmdProfileQuery(req)
	default:
		return Response{OK: false, Error: fmt.Sprintf("unknown command: %s", req.Cmd)}
	}
}

func (d *Daemon) processByName(name string) (*process.Process, Response, bool) {
	d.mu.Lock()
	proc, exists := d.processes[name]
	d.mu.Unlock()
	if !exists {
		return nil, Response{OK: false, Error: fmt.Sprintf("unknown process: %s", name)}, false
	}
	return proc, Response{}, true
}

func (d *Daemon) debugProcessByName(name string, includeHint bool) (*process.Process, Response, bool) {
	proc, resp, ok := d.processByName(name)
	if !ok {
		return nil, resp, false
	}
	if proc.IsDebugMode() {
		return proc, Response{}, true
	}

	if includeHint {
		return nil, Response{
			OK:    false,
			Error: fmt.Sprintf("process %s is not in debug mode (use: ascii run --debug %s)", name, name),
		}, false
	}
	return nil, Response{OK: false, Error: fmt.Sprintf("process %s is not in debug mode", name)}, false
}

func processSnapshotToInfo(snapshot process.Snapshot) ProcessInfo {
	info := ProcessInfo{
		Name:     snapshot.Name,
		State:    snapshot.State.String(),
		PID:      snapshot.PID,
		Lang:     snapshot.Lang,
		ExitCode: snapshot.ExitCode,
		Restarts: snapshot.Restarts,
	}
	if !snapshot.StartedAt.IsZero() {
		info.StartedAt = snapshot.StartedAt.Format(constants.TimeFormatHMS)
	}
	return info
}

func (d *Daemon) registerRun(name string, proc *process.Process, replacedPID int) (pid int, runID string) {
	pid = proc.GetPID()
	runID = newRunID(name)

	d.mu.Lock()
	defer d.mu.Unlock()

	if replacedPID > 0 {
		delete(d.pidIndex, replacedPID)
	}
	d.pidIndex[pid] = proc
	d.runIDs[name] = runID

	return pid, runID
}

func (d *Daemon) unregisterRun(name string, pid int) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if pid > 0 {
		delete(d.pidIndex, pid)
	}
	delete(d.runIDs, name)
}

func (d *Daemon) beginRunStore(name, runID string, proc *process.Process) error {
	if d.ingestor == nil {
		return nil
	}

	gitCommit, gitBranch, gitDirty := gitContextForPath(proc.Config.Path)
	return d.ingestor.BeginRun(store.RunMeta{
		RunID:       runID,
		ProcessName: name,
		StartedAt:   time.Now(),
		Status:      constants.RunStatusRunning,
		GitCommit:   gitCommit,
		GitBranch:   gitBranch,
		GitDirty:    gitDirty,
	})
}

func (d *Daemon) cmdRun(name, profile string, extraArgs []string, debug bool) Response {
	proc, resp, ok := d.processByName(name)
	if !ok {
		return resp
	}

	if profile != "" && profile != "--" {
		if _, exists := proc.Config.Args[profile]; !exists {
			availableProfiles := make([]string, 0, len(proc.Config.Args))
			for profileName := range proc.Config.Args {
				availableProfiles = append(availableProfiles, profileName)
			}
			sort.Strings(availableProfiles)
			if len(availableProfiles) == 0 {
				return Response{OK: false, Error: fmt.Sprintf("no arg profiles configured for %s", name)}
			}
			return Response{
				OK:    false,
				Error: fmt.Sprintf("unknown arg profile %q for %s. Available: %v", profile, name, availableProfiles),
			}
		}
	}

	proc.SetRunCmd(proc.Config.ResolveRunCmd(profile, extraArgs))

	ghostPID, _ := process.FindGhostPID(proc.Config)
	if ghostPID > 0 {
		return Response{
			OK:    false,
			Error: fmt.Sprintf("found existing process (pid %d) that may be a prior instance of %s. Use 'ascii kill-ghost %s' or stop it manually.", ghostPID, name, name),
			Data:  map[string]int{"ghost_pid": ghostPID},
		}
	}

	if err := proc.Build(); err != nil {
		return Response{OK: false, Error: err.Error()}
	}

	var startErr error
	if debug {
		startErr = proc.StartDebug()
	} else {
		startErr = proc.Start()
	}
	if startErr != nil {
		return Response{OK: false, Error: startErr.Error()}
	}

	pid, runID := d.registerRun(name, proc, 0)

	if debug && d.ingestor != nil {
		proc.SetTraceIngestFn(func(line process.LogLine) {
			d.mu.Lock()
			rid := d.runIDs[name]
			d.mu.Unlock()
			if rid == "" {
				return
			}
			entry := processLineToProtoEntry(line)
			d.ingestor.Ingest(store.Input{
				RunID:       rid,
				ProcessName: name,
				ProcessPID:  proc.GetPID(),
				Entry:       entry,
				ReceivedAt:  time.Now(),
			})
		})
	}
	if err := d.beginRunStore(name, runID, proc); err != nil {
		_ = proc.Stop()
		d.unregisterRun(name, pid)
		return Response{OK: false, Error: fmt.Sprintf("failed to initialize run store: %v", err)}
	}

	return Response{OK: true, Data: map[string]interface{}{"pid": pid, "run_id": runID}}
}

func (d *Daemon) cmdStop(name string) Response {
	proc, resp, ok := d.processByName(name)
	if !ok {
		return resp
	}

	pid := proc.GetPID()
	if err := proc.Stop(); err != nil {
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
	proc, resp, ok := d.processByName(name)
	if !ok {
		return resp
	}

	oldPID := proc.GetPID()

	d.mu.Lock()
	oldRunID := d.runIDs[name]
	d.mu.Unlock()

	if err := proc.Restart(); err != nil {
		return Response{OK: false, Error: err.Error()}
	}

	if d.ingestor != nil && oldRunID != "" {
		_ = d.ingestor.EndRun(store.RunMeta{
			RunID:       oldRunID,
			ProcessName: name,
			EndedAt:     time.Now(),
			Status:      constants.RunStatusStopped,
		})
	}

	newPID, runID := d.registerRun(name, proc, oldPID)
	if err := d.beginRunStore(name, runID, proc); err != nil {
		_ = proc.Stop()
		d.unregisterRun(name, proc.GetPID())
		return Response{OK: false, Error: fmt.Sprintf("failed to initialize run store after restart: %v", err)}
	}

	return Response{OK: true, Data: map[string]interface{}{"pid": newPID, "run_id": runID}}
}

func (d *Daemon) cmdStatus() Response {
	d.mu.Lock()
	processes := make([]*process.Process, 0, len(d.processes))
	for _, proc := range d.processes {
		processes = append(processes, proc)
	}
	d.mu.Unlock()

	infos := make([]ProcessInfo, 0, len(processes))
	for _, proc := range processes {
		infos = append(infos, processSnapshotToInfo(proc.Info()))
	}

	return Response{OK: true, Data: infos}
}

func (d *Daemon) cmdStatusOne(name string) Response {
	proc, resp, ok := d.processByName(name)
	if !ok {
		return resp
	}
	return Response{OK: true, Data: processSnapshotToInfo(proc.Info())}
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
	defer d.mu.Unlock()

	d.cfg = cfg

	for name, processConfig := range cfg.Processes {
		existing, exists := d.processes[name]
		if !exists {
			d.processes[name] = process.New(name, processConfig)
			continue
		}
		if existing.GetState() == process.StateStopped {
			existing.Config = processConfig
		}
	}

	d.pidIndex = make(map[int]*process.Process)
	for _, proc := range d.processes {
		snapshot := proc.Info()
		if snapshot.State == process.StateRunning && snapshot.PID > 0 {
			d.pidIndex[snapshot.PID] = proc
		}
	}

	for name := range d.runIDs {
		if _, exists := d.processes[name]; !exists {
			delete(d.runIDs, name)
		}
	}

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

func (d *Daemon) cmdTraceSet(name, functionName string) Response {
	proc, resp, ok := d.debugProcessByName(name, true)
	if !ok {
		return resp
	}
	delve := proc.DelveClient()
	if delve == nil {
		return Response{OK: false, Error: "delve client not available"}
	}

	tracepoint, err := delve.SetTracepoint(functionName)
	if err != nil {
		return Response{OK: false, Error: err.Error()}
	}

	return Response{OK: true, Data: map[string]interface{}{"id": tracepoint.ID, "func": tracepoint.FuncName}}
}

func (d *Daemon) cmdTraceList(name string) Response {
	proc, resp, ok := d.debugProcessByName(name, false)
	if !ok {
		return resp
	}
	delve := proc.DelveClient()
	if delve == nil {
		return Response{OK: false, Error: "delve client not available"}
	}

	tracepoints, err := delve.ListTracepoints()
	if err != nil {
		return Response{OK: false, Error: err.Error()}
	}

	result := make([]map[string]interface{}, 0, len(tracepoints))
	for _, tracepoint := range tracepoints {
		result = append(result, map[string]interface{}{
			"id":        tracepoint.ID,
			"func":      tracepoint.FuncName,
			"hit_count": tracepoint.HitCount,
		})
	}
	return Response{OK: true, Data: result}
}

func (d *Daemon) cmdTraceClear(name, tracepointID string) Response {
	proc, resp, ok := d.debugProcessByName(name, false)
	if !ok {
		return resp
	}
	delve := proc.DelveClient()
	if delve == nil {
		return Response{OK: false, Error: "delve client not available"}
	}

	id := -1 // clear all
	if tracepointID != constants.TraceClearAll {
		parsed, err := strconv.Atoi(tracepointID)
		if err != nil {
			return Response{OK: false, Error: fmt.Sprintf("invalid tracepoint id: %s", tracepointID)}
		}
		id = parsed
	}

	if err := delve.ClearTracepoint(id); err != nil {
		return Response{OK: false, Error: err.Error()}
	}
	return Response{OK: true}
}

func parseLastDur(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return time.Time{}
	}
	return time.Now().Add(-d)
}

func (d *Daemon) cmdLogsQuery(req Request) Response {
	if d.querySvc == nil {
		return Response{OK: false, Error: "query service not available"}
	}

	since := parseLastDur(req.LastDur)

	switch {
	case req.InspectKey != "":
		res, err := d.querySvc.LogsInspect(querysvc.LogsInspectRequest{
			ProcessName: req.Name, DedupKey: req.InspectKey, Limit: req.Limit,
		})
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: res}

	case req.AroundKey != "":
		res, err := d.querySvc.LogsAround(querysvc.LogsAroundRequest{
			ProcessName: req.Name, DedupKey: req.AroundKey,
		})
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: res}

	case req.DiffWindow != "":
		if len(req.Components) == 0 {
			return Response{OK: false, Error: "--diff-window requires --component"}
		}
		dw, err := time.ParseDuration(req.DiffWindow)
		if err != nil {
			return Response{OK: false, Error: fmt.Sprintf("invalid diff-window duration: %v", err)}
		}
		res, err := d.querySvc.DiffWindows(querysvc.DiffWindowsRequest{
			ProcessName: req.Name, Component: req.Components[0], Window: dw,
		})
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: res}

	case req.Diff:
		if len(req.Components) == 0 {
			return Response{OK: false, Error: "--diff requires --component"}
		}
		res, err := d.querySvc.DiffRuns(querysvc.DiffRunsRequest{
			ProcessName: req.Name, Component: req.Components[0], BaselineRunID: req.DiffRun,
		})
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: res}

	default:
		res, err := d.querySvc.LogsAggregated(querysvc.LogsAggregatedRequest{
			ProcessName: req.Name,
			Levels:      req.Levels,
			Components:  req.Components,
			SourceFunc:  req.SourceFunc,
			Search:      req.Search,
			Since:       since,
			Limit:       req.Limit,
		})
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: res}
	}
}

func (d *Daemon) cmdProfileQuery(req Request) Response {
	if d.querySvc == nil {
		return Response{OK: false, Error: "query service not available"}
	}

	since := parseLastDur(req.LastDur)

	if req.Diff {
		res, err := d.querySvc.ProfileDiff(querysvc.ProfileDiffRequest{
			ProcessName:   req.Name,
			SourceFunc:    req.SourceFunc,
			BaselineRunID: req.DiffRun,
			Limit:         req.Limit,
		})
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: res}
	}

	res, err := d.querySvc.ProfileStats(querysvc.ProfileStatsRequest{
			ProcessName: req.Name,
			SourceFunc:  req.SourceFunc,
			SortBy:      req.SortBy,
			Since:       since,
			Limit:       req.Limit,
	})
	if err != nil {
		return Response{OK: false, Error: err.Error()}
	}
	return Response{OK: true, Data: res}
}
