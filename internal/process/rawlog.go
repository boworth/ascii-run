package process

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/bo/ascii/internal/constants"
)

// RawLogPath returns the path to the fallback log file, or empty if none has been opened yet.
func (p *Process) RawLogPath() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rawLogPath
}

// captureStream drains a stdout/stderr pipe from a running process.
// Raw output is written to the fallback log file rather than the ring buffer —
// the gRPC structured logger is the primary path for log lines in the TUI.
// Unstructured output (panics, third-party output) is preserved in the fallback file.
func (p *Process) captureStream(streamName string, scanner *bufio.Scanner) {
	for scanner.Scan() {
		p.writeRawLog(streamName, scanner.Text())
	}
}

// captureBuildOutput drains a pipe from a build command into the ring buffer
// so build output is visible in the TUI while building.
func (p *Process) captureBuildOutput(stream string, reader io.Reader) {
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		p.appendLine(LogLine{Stream: stream, Text: scanner.Text()})
	}
}

// writeRawLog writes a single line to the per-process fallback log file.
// The file is created lazily on the first call.
func (p *Process) writeRawLog(stream, text string) {
	p.mu.Lock()
	if p.rawLogFile == nil {
		f, path := openFallbackLogFile(p.Name)
		if f == nil {
			p.mu.Unlock()
			return
		}
		p.rawLogFile = f
		p.rawLogPath = path
	}
	f := p.rawLogFile
	p.mu.Unlock()

	fmt.Fprintf(f, "%s [%s] %s\n", time.Now().Format(constants.TimestampFormatMillis), stream, text)
}

// closeRawLog closes the fallback log file if it is open.
func (p *Process) closeRawLog() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.rawLogFile != nil {
		p.rawLogFile.Close()
		p.rawLogFile = nil
	}
}

func openFallbackLogFile(processName string) (f *os.File, path string) {
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, constants.AsciiDir, "logs")
	if err := os.MkdirAll(dir, constants.DirPerm); err != nil {
		return nil, ""
	}

	path = filepath.Join(dir, processName+".log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, constants.FilePerm)
	if err != nil {
		return nil, ""
	}
	return f, path
}
