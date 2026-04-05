package log

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/bo/ascii/internal/constants"
	pb "github.com/bo/ascii/proto/logpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var (
	fallbackMu   sync.Mutex
	fallbackFile *os.File
	fallbackPath string
)

// ensureFallbackFile lazily opens ~/.ascii/logs/<process>.log.
func ensureFallbackFile() *os.File {
	fallbackMu.Lock()
	defer fallbackMu.Unlock()
	if fallbackFile != nil {
		return fallbackFile
	}

	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, constants.AsciiDir, "logs")
	os.MkdirAll(dir, constants.DirPerm)

	name := os.Getenv("ASCII_PROCESS_NAME")
	if name == "" {
		name = "unknown"
	}
	fallbackPath = filepath.Join(dir, name+".log")

	f, err := os.OpenFile(fallbackPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, constants.FilePerm)
	if err != nil {
		return nil
	}
	fallbackFile = f
	return f
}

// FallbackLogPath returns the path to the fallback log file, or empty if none has been created.
func FallbackLogPath() string {
	fallbackMu.Lock()
	defer fallbackMu.Unlock()
	return fallbackPath
}

// Logger is a named logger that sends structured entries to the ascii harness.
// Create one per package/component via Logger().
type Logger struct {
	component string
}

// NewLogger creates a logger. Without arguments it auto-detects the component
// name from the caller's package path. Pass an explicit name to override:
//
//	log.NewLogger()          // auto-detect from package
//	log.NewLogger("http")   // explicit component name
func NewLogger(component ...string) *Logger {
	if len(component) > 0 {
		return &Logger{component: component[0]}
	}
	return &Logger{component: callerPackage(2)}
}

// callerPackage returns the package path of the caller at the given skip depth.
func callerPackage(skip int) string {
	pc, _, _, ok := runtime.Caller(skip)
	if !ok {
		return "unknown"
	}
	fn := runtime.FuncForPC(pc)
	if fn == nil {
		return "unknown"
	}
	// fn.Name() returns e.g. "github.com/bo/ascii/testproject.main"
	name := fn.Name()
	// trim function name to get package
	if idx := strings.LastIndex(name, "."); idx >= 0 {
		name = name[:idx]
	}
	// take just the last path segment(s) for readability
	parts := strings.Split(name, "/")
	if len(parts) > 2 {
		return strings.Join(parts[len(parts)-2:], "/")
	}
	if len(parts) > 0 {
		return parts[len(parts)-1]
	}
	return name
}

// callerInfo returns file, line, function name for the caller at the given skip depth.
func callerInfo(skip int) (string, int, string) {
	pc, file, line, ok := runtime.Caller(skip)
	if !ok {
		return "unknown", 0, "unknown"
	}
	fn := runtime.FuncForPC(pc)
	funcName := "unknown"
	if fn != nil {
		full := fn.Name()
		if idx := strings.LastIndex(full, "."); idx >= 0 {
			funcName = full[idx+1:]
		}
	}
	// shorten file path
	if idx := strings.LastIndex(file, "/"); idx >= 0 {
		file = file[idx+1:]
	}
	return file, line, funcName
}

// Info starts a new INFO-level entry.
func (l *Logger) Info(msg string) *Entry {
	file, line, fn := callerInfo(2)
	return newEntry(l, pb.Level_INFO, msg, file, line, fn)
}

// Warn starts a new WARN-level entry.
func (l *Logger) Warn(msg string) *Entry {
	file, line, fn := callerInfo(2)
	return newEntry(l, pb.Level_WARN, msg, file, line, fn)
}

// Error starts a new ERROR-level entry.
func (l *Logger) Error(msg string) *Entry {
	file, line, fn := callerInfo(2)
	return newEntry(l, pb.Level_ERROR, msg, file, line, fn)
}

// Debug starts a new DEBUG-level entry.
func (l *Logger) Debug(msg string) *Entry {
	file, line, fn := callerInfo(2)
	return newEntry(l, pb.Level_DEBUG, msg, file, line, fn)
}

// ASCII sends a pre-formatted display block to the TUI.
func (l *Logger) ASCII(content string) {
	file, line, fn := callerInfo(2)
	entry := &pb.LogEntry{
		Time:      timestamppb.New(time.Now()),
		Level:     pb.Level_INFO,
		Type:      pb.EntryType_ASCII,
		Component: l.component,
		Message:   content,
		Source: &pb.SourceLocation{
			File: file,
			Line: int32(line),
			Func: fn,
		},
	}
	l.send(entry)
}

// Dump serializes any value and sends it as a backend-only trace entry.
// Silently dropped when harness is not running.
func (l *Logger) Dump(label string, val any) {
	ensureConn()
	if !conn.isConnected() {
		return // no-op without harness
	}

	file, line, fn := callerInfo(2)
	data, err := json.Marshal(val)
	if err != nil {
		data = []byte(fmt.Sprintf("%+v", val))
	}

	entry := &pb.LogEntry{
		Time:      timestamppb.New(time.Now()),
		Type:      pb.EntryType_DUMP,
		Component: l.component,
		Message:   label,
		Fields: []*pb.Field{
			{Key: "data", Value: string(data)},
		},
		Source: &pb.SourceLocation{
			File: file,
			Line: int32(line),
			Func: fn,
		},
	}
	conn.enqueue(entry)
}

// send dispatches an entry to the harness or falls back to a log file.
func (l *Logger) send(entry *pb.LogEntry) {
	ensureConn()

	connected := conn.isConnected()
	if !connected {
		l.fileFallback(entry)
		// Never queue ASCII/DUMP while disconnected.
		if entry.Type != pb.EntryType_STANDARD {
			return
		}
	}

	conn.enqueue(entry)
}

// fileFallback writes an entry to ~/.ascii/logs/<process>.log when gRPC is down.
// The file is created lazily. ASCII and DUMP entries are silently dropped.
func (l *Logger) fileFallback(entry *pb.LogEntry) {
	if entry.Type != pb.EntryType_STANDARD {
		return
	}
	f := ensureFallbackFile()
	if f == nil {
		return
	}

	level := strings.ToUpper(entry.Level.String())
	ts := time.Now().Format(constants.TimestampFormatMillis)

	var buf strings.Builder
	buf.WriteString(fmt.Sprintf("%s [%s] [%s] %s", ts, level, entry.Component, entry.Message))
	for _, field := range entry.Fields {
		buf.WriteString(fmt.Sprintf(" %s=%s", field.Key, field.Value))
	}
	if entry.Source != nil {
		buf.WriteString(fmt.Sprintf(" (%s:%d %s)", entry.Source.File, entry.Source.Line, entry.Source.Func))
	}
	buf.WriteString("\n")
	f.WriteString(buf.String())
}

// Close shuts down the gRPC connection, profiler flush loop, and fallback file.
// Call in main() defer if desired.
func Close() {
	prof.stop()
	conn.close()

	fallbackMu.Lock()
	if fallbackFile != nil {
		fallbackFile.Close()
		fallbackFile = nil
	}
	fallbackMu.Unlock()
}
