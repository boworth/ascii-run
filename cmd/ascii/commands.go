package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/bo/ascii/internal/config"
	"github.com/bo/ascii/internal/constants"
	"github.com/bo/ascii/internal/daemon"
	"github.com/bo/ascii/internal/mcp"
	"github.com/bo/ascii/internal/process"
	querysvc "github.com/bo/ascii/internal/query"
)

func cmdRun(name, profile string, extraArgs []string, debug bool) {
	resp := sendCmd(daemon.Request{Cmd: "run", Name: name, Profile: profile, Args: extraArgs, Debug: debug})
	if !resp.OK {
		fmt.Fprintf(os.Stderr, "error: %s\n", resp.Error)
		// check for ghost process
		if data, ok := resp.Data.(map[string]interface{}); ok {
			if pid, ok := data["ghost_pid"]; ok {
				fmt.Fprintf(os.Stderr, "\nTo kill the ghost process: ascii kill-ghost %s\n", name)
				_ = pid
			}
		}
		os.Exit(1)
	}
	if data, ok := resp.Data.(map[string]interface{}); ok {
		fmt.Printf("%s started (pid %v)\n", name, data["pid"])
	}
}

func cmdTraceSet(name, funcName string) {
	resp := sendCmd(daemon.Request{Cmd: "trace_set", Name: name, Args: []string{funcName}})
	if !resp.OK {
		fmt.Fprintf(os.Stderr, "error: %s\n", resp.Error)
		os.Exit(1)
	}
	if data, ok := resp.Data.(map[string]interface{}); ok {
		fmt.Printf("tracepoint set: id=%v func=%v\n", data["id"], data["func"])
	}
}

func cmdTraceList(name string) {
	resp := sendCmd(daemon.Request{Cmd: "trace_list", Name: name})
	if !resp.OK {
		fmt.Fprintf(os.Stderr, "error: %s\n", resp.Error)
		os.Exit(1)
	}
	if data, ok := resp.Data.([]interface{}); ok {
		if len(data) == 0 {
			fmt.Println("no active tracepoints")
			return
		}
		for _, item := range data {
			if tp, ok := item.(map[string]interface{}); ok {
				fmt.Printf("  id=%-4v func=%-40v hits=%v\n", tp["id"], tp["func"], tp["hit_count"])
			}
		}
	}
}

func cmdTraceClear(name, id string) {
	resp := sendCmd(daemon.Request{Cmd: "trace_clear", Name: name, Args: []string{id}})
	if !resp.OK {
		fmt.Fprintf(os.Stderr, "error: %s\n", resp.Error)
		os.Exit(1)
	}
	if id == constants.TraceClearAll {
		fmt.Println("all tracepoints cleared")
	} else {
		fmt.Printf("tracepoint %s cleared\n", id)
	}
}

func cmdStop(name string) {
	resp := sendCmd(daemon.Request{Cmd: "stop", Name: name})
	if !resp.OK {
		fmt.Fprintf(os.Stderr, "error: %s\n", resp.Error)
		os.Exit(1)
	}
	fmt.Printf("%s stopped\n", name)
}

func cmdRestart(name string) {
	resp := sendCmd(daemon.Request{Cmd: "restart", Name: name})
	if !resp.OK {
		fmt.Fprintf(os.Stderr, "error: %s\n", resp.Error)
		os.Exit(1)
	}
	if data, ok := resp.Data.(map[string]interface{}); ok {
		fmt.Printf("%s restarted (pid %v)\n", name, data["pid"])
	}
}

func cmdStatus() {
	if !daemon.IsRunning() {
		exitWithCmdError("status", "", "daemon is not running")
	}

	resp := sendCmd(daemon.Request{Cmd: "status"})
	if !resp.OK {
		exitWithCmdError("status", "", resp.Error)
	}

	printJSON(map[string]any{"processes": resp.Data})
}

func cmdMetrics() {
	if !daemon.IsRunning() {
		exitWithCmdError("metrics", "", "daemon is not running")
	}

	resp := sendCmd(daemon.Request{Cmd: "metrics"})
	if !resp.OK {
		exitWithCmdError("metrics", "", resp.Error)
	}

	printJSON(map[string]any{"processes": map[string]any{"daemon": resp.Data}})
}

func cmdLogs(name string, args []string) {
	svc, err := querysvc.NewDuckDBService(daemon.AgentStorePath())
	if err != nil {
		exitWithCmdError("logs", name, err.Error())
	}
	defer svc.Close()

	var (
		levels     []string
		components []string
		sourceFunc string
		search     string
		since      time.Time
		limit      int
		inspectKey string
		aroundKey  string
		diff       bool
		diffRun    string
		diffWindow time.Duration
	)

	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() string {
			if i+1 >= len(args) {
				exitWithCmdError("logs", name, fmt.Sprintf("missing value for %s", a))
			}
			i++
			return args[i]
		}
		switch a {
		case "--level":
			levels = splitCSV(next())
		case "--component":
			components = splitCSV(next())
		case "--func":
			sourceFunc = next()
		case "--search":
			search = next()
		case "--last":
			d, err := time.ParseDuration(next())
			if err != nil {
				exitWithCmdError("logs", name, err.Error())
			}
			since = time.Now().Add(-d)
		case "--limit":
			n, err := strconv.Atoi(next())
			if err != nil {
				exitWithCmdError("logs", name, err.Error())
			}
			limit = n
		case "--inspect":
			inspectKey = next()
		case "--around":
			aroundKey = next()
		case "--diff":
			diff = true
		case "--diff-run":
			diffRun = next()
		case "--diff-window":
			d, err := time.ParseDuration(next())
			if err != nil {
				exitWithCmdError("logs", name, err.Error())
			}
			diffWindow = d
		default:
			exitWithCmdError("logs", name, fmt.Sprintf("unknown flag %s", a))
		}
	}

	if inspectKey != "" {
		res, err := svc.LogsInspect(querysvc.LogsInspectRequest{ProcessName: name, DedupKey: inspectKey, Limit: limit})
		if err != nil {
			exitWithCmdError("logs", name, err.Error())
		}
		printJSON(res)
		return
	}
	if aroundKey != "" {
		res, err := svc.LogsAround(querysvc.LogsAroundRequest{ProcessName: name, DedupKey: aroundKey})
		if err != nil {
			exitWithCmdError("logs", name, err.Error())
		}
		printJSON(res)
		return
	}
	if diffWindow > 0 {
		if len(components) == 0 {
			exitWithCmdError("logs", name, "--diff-window requires --component")
		}
		res, err := svc.DiffWindows(querysvc.DiffWindowsRequest{ProcessName: name, Component: components[0], Window: diffWindow})
		if err != nil {
			exitWithCmdError("logs", name, err.Error())
		}
		printJSON(res)
		return
	}
	if diff {
		if len(components) == 0 {
			exitWithCmdError("logs", name, "--diff requires --component")
		}
		res, err := svc.DiffRuns(querysvc.DiffRunsRequest{ProcessName: name, Component: components[0], BaselineRunID: diffRun})
		if err != nil {
			exitWithCmdError("logs", name, err.Error())
		}
		printJSON(res)
		return
	}

	res, err := svc.LogsAggregated(querysvc.LogsAggregatedRequest{
		ProcessName: name,
		Levels:      levels,
		Components:  components,
		SourceFunc:  sourceFunc,
		Search:      search,
		Since:       since,
		Limit:       limit,
	})
	if err != nil {
		exitWithCmdError("logs", name, err.Error())
	}
	printJSON(res)
}

func cmdProfile(name string, args []string) {
	svc, err := querysvc.NewDuckDBService(daemon.AgentStorePath())
	if err != nil {
		exitWithCmdError("profile", name, err.Error())
	}
	defer svc.Close()

	var (
		sourceFunc string
		sortBy     string
		since      time.Time
		limit      int
		diff       bool
		diffRun    string
	)

	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() string {
			if i+1 >= len(args) {
				exitWithCmdError("profile", name, fmt.Sprintf("missing value for %s", a))
			}
			i++
			return args[i]
		}
		switch a {
		case "--func":
			sourceFunc = next()
		case "--sort":
			sortBy = next()
		case "--last":
			d, err := time.ParseDuration(next())
			if err != nil {
				exitWithCmdError("profile", name, err.Error())
			}
			since = time.Now().Add(-d)
		case "--limit":
			n, err := strconv.Atoi(next())
			if err != nil {
				exitWithCmdError("profile", name, err.Error())
			}
			limit = n
		case "--diff":
			diff = true
		case "--diff-run":
			diffRun = next()
		default:
			exitWithCmdError("profile", name, fmt.Sprintf("unknown flag %s", a))
		}
	}

	if diff {
		res, err := svc.ProfileDiff(querysvc.ProfileDiffRequest{ProcessName: name, SourceFunc: sourceFunc, BaselineRunID: diffRun, Limit: limit})
		if err != nil {
			exitWithCmdError("profile", name, err.Error())
		}
		printJSON(res)
		return
	}

	res, err := svc.ProfileStats(querysvc.ProfileStatsRequest{ProcessName: name, SourceFunc: sourceFunc, SortBy: sortBy, Since: since, Limit: limit})
	if err != nil {
		exitWithCmdError("profile", name, err.Error())
	}
	printJSON(res)
}

func cmdMCP() {
	svc, err := querysvc.NewDuckDBService(daemon.AgentStorePath())
	if err != nil {
		fmt.Fprintf(os.Stderr, "error opening embedded store: %v\n", err)
		os.Exit(1)
	}
	defer svc.Close()

	server := mcp.NewServer(svc, os.Stdin, os.Stdout)
	if err := server.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "mcp server error: %v\n", err)
		os.Exit(1)
	}
}

func cmdKillGhost(name string) {
	// need to find the ghost first
	cwd, _ := os.Getwd()
	cfgPath, err := config.FindConfigPath(cwd)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	pcfg, ok := cfg.Processes[name]
	if !ok {
		fmt.Fprintf(os.Stderr, "unknown process: %s\n", name)
		os.Exit(1)
	}

	pid, err := process.FindGhostPID(pcfg)
	if err != nil || pid == 0 {
		fmt.Println("no ghost process found")
		return
	}

	fmt.Printf("found ghost process (pid %d). Kill it? [y/N] ", pid)
	var answer string
	fmt.Scanln(&answer)
	if answer != "y" && answer != "Y" {
		fmt.Println("aborted")
		return
	}

	if err := process.KillPID(pid); err != nil {
		fmt.Fprintf(os.Stderr, "failed to kill: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("killed pid %d\n", pid)
}

func cmdAdd(path string) {
	cwd, _ := os.Getwd()
	cfgPath, err := config.FindConfigPath(cwd)
	if err != nil {
		// no config exists yet — create one in cwd
		cfgPath = filepath.Join(cwd, config.ConfigFileName)
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		// new config
		cfg = &config.Config{Processes: make(map[string]*config.ProcessConfig)}
	}

	// resolve path
	absPath, err := filepath.Abs(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid path: %v\n", err)
		os.Exit(1)
	}

	// check if Makefile exists at this path
	if _, err := os.Stat(filepath.Join(absPath, "Makefile")); err != nil {
		// no Makefile here — check for subdirectories with Makefiles
		subs := findMakefileDirs(absPath)
		if len(subs) == 0 {
			fmt.Fprintf(os.Stderr, "error: no Makefile found at %s\n", absPath)
			fmt.Fprintf(os.Stderr, "\nascii requires a Makefile with 'build' and 'run' targets.\n")
			fmt.Fprintf(os.Stderr, "Either add a Makefile to this directory or specify a path:\n")
			fmt.Fprintf(os.Stderr, "  ascii add <path-to-project>\n")
			os.Exit(1)
		}
		if len(subs) == 1 {
			// one subdirectory found — use it
			absPath = subs[0]
			fmt.Printf("found Makefile at %s\n", absPath)
		} else {
			fmt.Fprintf(os.Stderr, "error: no Makefile in current directory, but found %d projects nearby:\n\n", len(subs))
			for _, s := range subs {
				rel, _ := filepath.Rel(absPath, s)
				if rel == "" {
					rel = s
				}
				fmt.Fprintf(os.Stderr, "  ascii add %s\n", rel)
			}
			fmt.Fprintf(os.Stderr, "\nSpecify which one to add.\n")
			os.Exit(1)
		}
	}

	// use directory name as process name
	name := filepath.Base(absPath)
	proc := &config.ProcessConfig{Path: absPath}

	if err := cfg.AddProcess(name, proc); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	if err := config.Save(cfgPath, cfg); err != nil {
		fmt.Fprintf(os.Stderr, "error saving config: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("added %s (%s, lang: %s)\n", name, absPath, proc.Lang)
	fmt.Printf("config: %s\n", cfgPath)

	// tell daemon to reload if running
	if daemon.IsRunning() {
		daemon.SendRequest(daemon.Request{Cmd: "reload"})
	}
}

func cmdList() {
	cwd, _ := os.Getwd()
	cfgPath, err := config.FindConfigPath(cwd)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	if len(cfg.Processes) == 0 {
		fmt.Println("no processes configured")
		return
	}

	fmt.Printf("%-20s %-6s %-40s %-20s\n", "NAME", "LANG", "PATH", "BUILD")
	fmt.Printf("%-20s %-6s %-40s %-20s\n", "----", "----", "----", "-----")
	for name, proc := range cfg.Processes {
		fmt.Printf("%-20s %-6s %-40s %-20s\n", name, proc.Lang, proc.Path, proc.Build)
	}
}

func cmdAttach(name string) {
	if !daemon.IsRunning() {
		fmt.Fprintf(os.Stderr, "daemon is not running\n")
		os.Exit(1)
	}

	// connect to daemon
	conn, err := net.Dial("unix", daemon.SocketPath())
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot connect to daemon: %v\n", err)
		os.Exit(1)
	}

	// send attach request
	reqData, _ := json.Marshal(daemon.Request{Cmd: "attach", Name: name})
	conn.Write(reqData)
	conn.Write([]byte("\n"))
	conn.SetDeadline(time.Now().Add(5 * time.Second))

	// read initial response
	reader := bufio.NewReader(conn)
	firstLine, err := reader.ReadBytes('\n')
	if err != nil {
		fmt.Fprintf(os.Stderr, "error reading from daemon: %v\n", err)
		os.Exit(1)
	}
	var resp daemon.Response
	if err := json.Unmarshal(firstLine, &resp); err != nil || !resp.OK {
		errMsg := "unknown error"
		if resp.Error != "" {
			errMsg = resp.Error
		}
		fmt.Fprintf(os.Stderr, "attach failed: %s\n", errMsg)
		os.Exit(1)
	}
	conn.SetDeadline(time.Time{}) // clear deadline for streaming

	// create a pipe: Go writes log lines to pw, TUI reads from pr via fd3
	pr, pw, err := os.Pipe()
	if err != nil {
		fmt.Fprintf(os.Stderr, "pipe error: %v\n", err)
		os.Exit(1)
	}

	// find tui.ts location — relative to the ascii binary
	exePath, _ := os.Executable()
	exeDir := filepath.Dir(exePath)
	tuiPath := filepath.Join(exeDir, "frontend", "tui.ts")
	// fallback: check if we're in the source tree
	if _, err := os.Stat(tuiPath); err != nil {
		// try relative to cwd
		tuiPath = filepath.Join("frontend", "tui.ts")
		if _, err := os.Stat(tuiPath); err != nil {
			fmt.Fprintf(os.Stderr, "cannot find tui.ts\n")
			os.Exit(1)
		}
	}

	// find bun
	bunPath, err := exec.LookPath("bun")
	if err != nil {
		// try common location
		home, _ := os.UserHomeDir()
		bunPath = filepath.Join(home, ".bun", "bin", "bun")
		if _, err := os.Stat(bunPath); err != nil {
			fmt.Fprintf(os.Stderr, "bun not found — install bun to use ascii attach\n")
			os.Exit(1)
		}
	}

	// launch TUI with fd3 as the log stream
	tuiCmd := exec.Command(bunPath, "run", tuiPath)
	tuiCmd.Stdin = os.Stdin
	tuiCmd.Stdout = os.Stdout
	tuiCmd.Stderr = os.Stderr
	tuiCmd.ExtraFiles = []*os.File{pr} // fd3 = pr
	tuiCmd.Env = append(os.Environ(), "ASCII_LOG_FD=3")

	if err := tuiCmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "failed to start TUI: %v\n", err)
		os.Exit(1)
	}
	pr.Close() // parent doesn't need the read end

	// pump daemon stream → pipe (which becomes fd3 in TUI)
	go func() {
		defer pw.Close()
		defer conn.Close()
		buf := make([]byte, attachReadBufSize)
		for {
			n, err := reader.Read(buf)
			if n > 0 {
				pw.Write(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()

	// wait for TUI to exit
	tuiCmd.Wait()
	conn.Close()
	pw.Close()
}

// findMakefileDirs looks one level deep for subdirectories containing a Makefile.
func findMakefileDirs(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var found []string
	for _, e := range entries {
		if !e.IsDir() || e.Name()[0] == '.' {
			continue
		}
		sub := filepath.Join(dir, e.Name())
		if _, err := os.Stat(filepath.Join(sub, "Makefile")); err == nil {
			found = append(found, sub)
		}
	}
	return found
}
