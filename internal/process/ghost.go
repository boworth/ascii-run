package process

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/bo/ascii/internal/config"
)

// FindGhostPID looks for a running process that appears to be a prior instance
// of the configured process. Returns 0 if none is found.
//
// Detection strategy:
//   - If the run command resolves to a named binary, scan /proc by executable name.
//   - If the run command is make/sh/bash (opaque), fall back to matching by working directory.
func FindGhostPID(cfg *config.ProcessConfig) (int, error) {
	runParts := strings.Fields(cfg.Run)
	if len(runParts) == 0 {
		return 0, nil
	}

	binaryName := filepath.Base(runParts[0])
	switch binaryName {
	case "make", "sh", "bash":
		return findGhostByCwd(cfg.Path)
	default:
		return findGhostByName(binaryName)
	}
}

// KillPID sends SIGKILL to the given process ID.
func KillPID(pid int) error {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return proc.Signal(syscall.SIGKILL)
}

// findGhostByName scans /proc for a running process whose executable name matches.
func findGhostByName(name string) (int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, nil // non-Linux or no /proc access
	}

	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}

		exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
		if err != nil {
			continue
		}

		if filepath.Base(exe) == name {
			return pid, nil
		}
	}

	return 0, nil
}

// findGhostByCwd scans /proc for a running process whose working directory
// matches the configured project path.
func findGhostByCwd(dir string) (int, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return 0, nil
	}

	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, nil
	}

	selfPID := os.Getpid()
	parentPID := os.Getppid()

	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid == selfPID || pid == parentPID {
			continue
		}

		cwd, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid))
		if err != nil {
			continue
		}

		if cwd == absDir {
			return pid, nil
		}
	}

	return 0, nil
}
