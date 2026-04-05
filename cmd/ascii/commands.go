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
	"github.com/bo/ascii/internal/skills"
	"github.com/bo/ascii/internal/mcp"
	"github.com/bo/ascii/internal/process"
	querysvc "github.com/bo/ascii/internal/query"
)

// argScanner is a lightweight positional argument consumer for manual CLI flag parsing.
// It replaces the manual i++/closure pattern in flag loops.
type argScanner struct {
	args    []string
	pos     int
	cmd     string // command name for error messages
	process string // process name for error messages
}

func newArgScanner(args []string, cmd, processName string) *argScanner {
	return &argScanner{args: args, cmd: cmd, process: processName}
}

func (s *argScanner) done() bool { return s.pos >= len(s.args) }

func (s *argScanner) peek() string {
	if s.done() {
		return ""
	}
	return s.args[s.pos]
}

func (s *argScanner) next() string {
	v := s.peek()
	s.pos++
	return v
}

// nextValue consumes the next argument as the value for a named flag.
// Exits with an error if there are no more arguments.
func (s *argScanner) nextValue(flag string) string {
	if s.done() {
		exitWithCmdError(s.cmd, s.process, fmt.Sprintf("missing value for %s", flag))
	}
	return s.next()
}

func (s *argScanner) nextDuration(flag string) time.Duration {
	raw := s.nextValue(flag)
	d, err := time.ParseDuration(raw)
	if err != nil {
		exitWithCmdError(s.cmd, s.process, fmt.Sprintf("invalid duration for %s: %v", flag, err))
	}
	return d
}

func (s *argScanner) nextInt(flag string) int {
	raw := s.nextValue(flag)
	n, err := strconv.Atoi(raw)
	if err != nil {
		exitWithCmdError(s.cmd, s.process, fmt.Sprintf("invalid integer for %s: %v", flag, err))
	}
	return n
}

func cmdSkills(args []string) {
	var topic, lang string
	if len(args) > 0 {
		topic = args[0]
	}
	if len(args) > 1 {
		lang = args[1]
	}
	doc, err := skills.Lookup(topic, lang)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	fmt.Print(doc)
}

func cmdRun(name, profile string, extraArgs []string, debug bool) {
	resp := sendCmd(daemon.Request{Cmd: daemon.CmdRun, Name: name, Profile: profile, Args: extraArgs, Debug: debug})
	if !resp.OK {
		fmt.Fprintf(os.Stderr, "error: %s\n", resp.Error)
		if data, ok := resp.Data.(map[string]interface{}); ok {
			if _, hasGhost := data["ghost_pid"]; hasGhost {
				fmt.Fprintf(os.Stderr, "\nTo kill the ghost process: ascii kill-ghost %s\n", name)
			}
		}
		os.Exit(1)
	}
	if data, ok := resp.Data.(map[string]interface{}); ok {
		fmt.Printf("%s started (pid %v)\n", name, data["pid"])
	}
}

func cmdStop(name string) {
	resp := sendCmd(daemon.Request{Cmd: daemon.CmdStop, Name: name})
	if !resp.OK {
		fmt.Fprintf(os.Stderr, "error: %s\n", resp.Error)
		os.Exit(1)
	}
	fmt.Printf("%s stopped\n", name)
}

func cmdRestart(name string) {
	resp := sendCmd(daemon.Request{Cmd: daemon.CmdRestart, Name: name})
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
	resp := sendCmd(daemon.Request{Cmd: daemon.CmdStatus})
	if !resp.OK {
		exitWithCmdError("status", "", resp.Error)
	}
	printJSON(map[string]any{"processes": resp.Data})
}

func cmdMetrics() {
	if !daemon.IsRunning() {
		exitWithCmdError("metrics", "", "daemon is not running")
	}
	resp := sendCmd(daemon.Request{Cmd: daemon.CmdMetrics})
	if !resp.OK {
		exitWithCmdError("metrics", "", resp.Error)
	}
	printJSON(map[string]any{"processes": map[string]any{"daemon": resp.Data}})
}

func cmdLogs(name string, rawArgs []string) {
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

	scanner := newArgScanner(rawArgs, "logs", name)
	for !scanner.done() {
		switch flag := scanner.next(); flag {
		case "--level":
			levels = splitCSV(scanner.nextValue(flag))
		case "--component":
			components = splitCSV(scanner.nextValue(flag))
		case "--func":
			sourceFunc = scanner.nextValue(flag)
		case "--search":
			search = scanner.nextValue(flag)
		case "--last":
			since = time.Now().Add(-scanner.nextDuration(flag))
		case "--limit":
			limit = scanner.nextInt(flag)
		case "--inspect":
			inspectKey = scanner.nextValue(flag)
		case "--around":
			aroundKey = scanner.nextValue(flag)
		case "--diff":
			diff = true
		case "--diff-run":
			diffRun = scanner.nextValue(flag)
		case "--diff-window":
			diffWindow = scanner.nextDuration(flag)
		default:
			exitWithCmdError("logs", name, fmt.Sprintf("unknown flag %s", flag))
		}
	}

	switch {
	case inspectKey != "":
		res, err := svc.LogsInspect(querysvc.LogsInspectRequest{ProcessName: name, DedupKey: inspectKey, Limit: limit})
		if err != nil {
			exitWithCmdError("logs", name, err.Error())
		}
		printJSON(res)

	case aroundKey != "":
		res, err := svc.LogsAround(querysvc.LogsAroundRequest{ProcessName: name, DedupKey: aroundKey})
		if err != nil {
			exitWithCmdError("logs", name, err.Error())
		}
		printJSON(res)

	case diffWindow > 0:
		if len(components) == 0 {
			exitWithCmdError("logs", name, "--diff-window requires --component")
		}
		res, err := svc.DiffWindows(querysvc.DiffWindowsRequest{ProcessName: name, Component: components[0], Window: diffWindow})
		if err != nil {
			exitWithCmdError("logs", name, err.Error())
		}
		printJSON(res)

	case diff:
		if len(components) == 0 {
			exitWithCmdError("logs", name, "--diff requires --component")
		}
		res, err := svc.DiffRuns(querysvc.DiffRunsRequest{ProcessName: name, Component: components[0], BaselineRunID: diffRun})
		if err != nil {
			exitWithCmdError("logs", name, err.Error())
		}
		printJSON(res)

	default:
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
}

func cmdProfile(name string, rawArgs []string) {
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

	scanner := newArgScanner(rawArgs, "profile", name)
	for !scanner.done() {
		switch flag := scanner.next(); flag {
		case "--func":
			sourceFunc = scanner.nextValue(flag)
		case "--sort":
			sortBy = scanner.nextValue(flag)
		case "--last":
			since = time.Now().Add(-scanner.nextDuration(flag))
		case "--limit":
			limit = scanner.nextInt(flag)
		case "--diff":
			diff = true
		case "--diff-run":
			diffRun = scanner.nextValue(flag)
		default:
			exitWithCmdError("profile", name, fmt.Sprintf("unknown flag %s", flag))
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

func cmdTraceSet(name, funcName string) {
	resp := sendCmd(daemon.Request{Cmd: daemon.CmdTraceSet, Name: name, Args: []string{funcName}})
	if !resp.OK {
		fmt.Fprintf(os.Stderr, "error: %s\n", resp.Error)
		os.Exit(1)
	}
	if data, ok := resp.Data.(map[string]interface{}); ok {
		fmt.Printf("tracepoint set: id=%v func=%v\n", data["id"], data["func"])
	}
}

func cmdTraceList(name string) {
	resp := sendCmd(daemon.Request{Cmd: daemon.CmdTraceList, Name: name})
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
	resp := sendCmd(daemon.Request{Cmd: daemon.CmdTraceClear, Name: name, Args: []string{id}})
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
		cfgPath = filepath.Join(cwd, config.ConfigFileName)
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		cfg = &config.Config{Processes: make(map[string]*config.ProcessConfig)}
	}

	absPath, err := filepath.Abs(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid path: %v\n", err)
		os.Exit(1)
	}

	if _, err := os.Stat(filepath.Join(absPath, "Makefile")); err != nil {
		absPath = resolveMakefileDir(absPath)
	}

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

	if daemon.IsRunning() {
		_, _ = daemon.SendRequest(daemon.Request{Cmd: daemon.CmdReload})
	}
}

// resolveMakefileDir finds a unique subdirectory containing a Makefile.
// Exits with an error if none or multiple are found.
func resolveMakefileDir(baseDir string) string {
	subs := findMakefileDirs(baseDir)
	switch len(subs) {
	case 0:
		fmt.Fprintf(os.Stderr, "error: no Makefile found at %s\n", baseDir)
		fmt.Fprintf(os.Stderr, "\nascii requires a Makefile with 'build' and 'run' targets.\n")
		fmt.Fprintf(os.Stderr, "Either add a Makefile to this directory or specify a path:\n")
		fmt.Fprintf(os.Stderr, "  ascii add <path-to-project>\n")
		os.Exit(1)
	case 1:
		fmt.Printf("found Makefile at %s\n", subs[0])
		return subs[0]
	default:
		fmt.Fprintf(os.Stderr, "error: no Makefile in current directory, but found %d projects nearby:\n\n", len(subs))
		for _, s := range subs {
			rel, _ := filepath.Rel(baseDir, s)
			if rel == "" {
				rel = s
			}
			fmt.Fprintf(os.Stderr, "  ascii add %s\n", rel)
		}
		fmt.Fprintf(os.Stderr, "\nSpecify which one to add.\n")
		os.Exit(1)
	}
	panic("unreachable")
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

	conn, reader := dialAndHandshakeAttach(name)
	pr, pw := openAttachPipe()
	tuiCmd := launchTUI(pr)
	pr.Close()

	go pumpAttachStream(reader, conn, pw)

	tuiCmd.Wait()
	conn.Close()
	pw.Close()
}

func dialAndHandshakeAttach(name string) (net.Conn, *bufio.Reader) {
	conn, err := net.Dial("unix", daemon.SocketPath())
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot connect to daemon: %v\n", err)
		os.Exit(1)
	}

	reqData, _ := json.Marshal(daemon.Request{Cmd: daemon.CmdAttach, Name: name})
	conn.Write(reqData)
	conn.Write([]byte("\n"))
	conn.SetDeadline(time.Now().Add(5 * time.Second))

	reader := bufio.NewReader(conn)
	firstLine, err := reader.ReadBytes('\n')
	if err != nil {
		fmt.Fprintf(os.Stderr, "error reading from daemon: %v\n", err)
		os.Exit(1)
	}

	var resp daemon.Response
	if err := json.Unmarshal(firstLine, &resp); err != nil || !resp.OK {
		errMsg := resp.Error
		if errMsg == "" {
			errMsg = "unknown error"
		}
		fmt.Fprintf(os.Stderr, "attach failed: %s\n", errMsg)
		os.Exit(1)
	}

	conn.SetDeadline(time.Time{}) // clear for streaming
	return conn, reader
}

func openAttachPipe() (pr, pw *os.File) {
	pr, pw, err := os.Pipe()
	if err != nil {
		fmt.Fprintf(os.Stderr, "pipe error: %v\n", err)
		os.Exit(1)
	}
	return pr, pw
}

func launchTUI(logPipe *os.File) *exec.Cmd {
	tuiPath := resolveTUIPath()
	bunPath := resolveBunPath()

	cmd := exec.Command(bunPath, "run", tuiPath)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.ExtraFiles = []*os.File{logPipe} // fd3 = log stream
	cmd.Env = append(os.Environ(), "ASCII_LOG_FD=3")

	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "failed to start TUI: %v\n", err)
		os.Exit(1)
	}
	return cmd
}

func resolveTUIPath() string {
	exePath, _ := os.Executable()
	candidates := []string{
		filepath.Join(filepath.Dir(exePath), "frontend", "tui.ts"),
		filepath.Join("frontend", "tui.ts"),
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	fmt.Fprintf(os.Stderr, "cannot find tui.ts\n")
	os.Exit(1)
	panic("unreachable")
}

func resolveBunPath() string {
	if path, err := exec.LookPath("bun"); err == nil {
		return path
	}
	home, _ := os.UserHomeDir()
	fallback := filepath.Join(home, ".bun", "bin", "bun")
	if _, err := os.Stat(fallback); err == nil {
		return fallback
	}
	fmt.Fprintf(os.Stderr, "bun not found — install bun to use ascii attach\n")
	os.Exit(1)
	panic("unreachable")
}

func pumpAttachStream(reader *bufio.Reader, conn net.Conn, pw *os.File) {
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
}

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
