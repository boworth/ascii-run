package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/bo/ascii/internal/config"
	"github.com/bo/ascii/internal/constants"
	"github.com/bo/ascii/internal/daemon"
)

const (
	daemonPollAttempts = 50
	daemonPollInterval = 100 * time.Millisecond
	attachReadBufSize  = 4096
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	cmd := os.Args[1]

	switch cmd {
	case "skills":
		cmdSkills(os.Args[2:])
	case "daemon":
		runDaemon()
	case "run":
		requireArg(2, "process name")
		ensureDaemon()
		debug, filtered := extractFlag(os.Args[2:], "--debug")
		name, profile, extra := parseRunArgs(filtered)
		cmdRun(name, profile, extra, debug)
	case "stop":
		requireArg(2, "process name")
		cmdStop(os.Args[2])
	case "restart":
		requireArg(2, "process name")
		ensureDaemon()
		cmdRestart(os.Args[2])
	case "status":
		cmdStatus()
	case "metrics":
		cmdMetrics()
	case "logs":
		requireArg(2, "process name")
		cmdLogs(os.Args[2], os.Args[3:])
	case "profile":
		requireArg(2, "process name")
		cmdProfile(os.Args[2], os.Args[3:])
	case "kill-ghost":
		requireArg(2, "process name")
		cmdKillGhost(os.Args[2])
	case "add":
		path := "."
		if len(os.Args) > 2 {
			path = os.Args[2]
		}
		cmdAdd(path)
	case "list":
		cmdList()
	case "attach":
		requireArg(2, "process name")
		cmdAttach(os.Args[2])
	case "mcp":
		cmdMCP()
	case "trace":
		if len(os.Args) < 3 {
			fmt.Fprintf(os.Stderr, "usage: ascii trace <set|list|clear> <process> [func|id]\n")
			os.Exit(1)
		}
		switch os.Args[2] {
		case "set":
			requireArg(3, "process name")
			requireArg(4, "function name")
			cmdTraceSet(os.Args[3], os.Args[4])
		case "list":
			requireArg(3, "process name")
			cmdTraceList(os.Args[3])
		case "clear":
			requireArg(3, "process name")
			id := constants.TraceClearAll
			if len(os.Args) > 4 {
				id = os.Args[4]
			}
			cmdTraceClear(os.Args[3], id)
		default:
			fmt.Fprintf(os.Stderr, "unknown trace subcommand: %s\n", os.Args[2])
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", cmd)
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Fprintf(os.Stderr, `ascii — process manager for dev workflows

Usage:
  ascii skills [topic] [lang] Load a skill (process-manager, logger, profiler, debugger)
  ascii run [--debug] <name> [profile] [-- args...]  Build and start a process
  ascii stop <name>       Stop a running process
  ascii restart <name>    Restart a process
  ascii status            Show all process states (JSON)
  ascii metrics           Show daemon ingestion/store metrics (JSON)
  ascii logs <name>       Query logs (JSON)
  ascii profile <name>    Query profile stats/diff (JSON)
  ascii attach <name>     Open TUI to watch a running process
  ascii mcp               Start MCP stdio server (DB/query layer only)
  ascii add <path>        Add a project to ascii.yaml
  ascii list              List configured processes
  ascii kill-ghost <name> Kill a ghost process from a prior run
  ascii trace set <name> <func>  Set a tracepoint on a function (debug mode)
  ascii trace list <name>       List active tracepoints
  ascii trace clear <name> [id] Clear tracepoints (all or by id)
  ascii daemon            Start the daemon (usually auto-started)
`)
}

func requireArg(idx int, what string) {
	if len(os.Args) <= idx {
		fmt.Fprintf(os.Stderr, "missing argument: %s\n", what)
		os.Exit(1)
	}
}

// ensureDaemon starts the daemon if it's not already running.
func ensureDaemon() {
	if daemon.IsRunning() {
		return
	}

	// find config
	cwd, _ := os.Getwd()
	cfgPath, err := config.FindConfigPath(cwd)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	// start daemon as a background process
	exe, _ := os.Executable()
	cmd := exec.Command(exe, "daemon", "--config", cfgPath)
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.Stdin = nil
	// fully detach
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "failed to start daemon: %v\n", err)
		os.Exit(1)
	}
	cmd.Process.Release()

	// wait for daemon to be ready
	for i := 0; i < daemonPollAttempts; i++ {
		time.Sleep(daemonPollInterval)
		if daemon.IsRunning() {
			return
		}
	}
	fmt.Fprintf(os.Stderr, "daemon failed to start within 5s\n")
	os.Exit(1)
}

func runDaemon() {
	var cfgPath string
	// check for --config flag
	for i, arg := range os.Args {
		if arg == "--config" && i+1 < len(os.Args) {
			cfgPath = os.Args[i+1]
			break
		}
	}

	if cfgPath == "" {
		cwd, _ := os.Getwd()
		var err error
		cfgPath, err = config.FindConfigPath(cwd)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error loading config: %v\n", err)
		os.Exit(1)
	}

	d := daemon.New(cfgPath, cfg)
	if err := d.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "daemon error: %v\n", err)
		os.Exit(1)
	}
}

func sendCmd(req daemon.Request) *daemon.Response {
	resp, err := daemon.SendRequest(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	return resp
}

// parseRunArgs parses: name [profile] [-- extra args...]
// e.g. "testproject debug" → name=testproject, profile=debug
// e.g. "testproject -- --port 8080" → name=testproject, extra=[--port, 8080]
// e.g. "testproject debug -- --extra" → name=testproject, profile=debug, extra=[--extra]
func parseRunArgs(args []string) (name, profile string, extra []string) {
	if len(args) == 0 {
		return
	}
	name = args[0]
	args = args[1:]

	for i, a := range args {
		if a == "--" {
			extra = args[i+1:]
			return
		}
		if profile == "" {
			profile = a
		}
	}
	return
}

func extractFlag(args []string, flag string) (bool, []string) {
	found := false
	var out []string
	for _, a := range args {
		if a == flag {
			found = true
		} else {
			out = append(out, a)
		}
	}
	return found, out
}

func printJSON(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		exitWithCmdError("internal", "", err.Error())
	}
	fmt.Fprintln(os.Stdout, string(b))
}

func exitWithCmdError(command, process, message string) {
	errPayload := map[string]string{"error": message, "command": command, "process": process}
	b, _ := json.Marshal(errPayload)
	fmt.Fprintln(os.Stderr, string(b))
	os.Exit(1)
}

func splitCSV(v string) []string {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
