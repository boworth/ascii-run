package constants

// File permissions
const (
	DirPerm  = 0755
	FilePerm = 0644
)

// Timestamp formats
const (
	TimestampFormatMillis = "2006-01-02 15:04:05.000"
	TimeFormatHMS         = "15:04:05"
)

// Run status strings
const (
	RunStatusRunning = "running"
	RunStatusStopped = "stopped"
	RunStatusCrashed = "crashed"
)

// gRPC metadata keys
const MetadataKeyProcess = "x-ascii-process"

// Default empty JSON
const EmptyJSON = "{}"

// Trace command sentinel
const TraceClearAll = "all"

// Log levels
const (
	LevelDebug = "debug"
	LevelInfo  = "info"
	LevelWarn  = "warn"
	LevelError = "error"
)

// Entry types (as stored in DB)
const (
	EntryTypeStandard = "standard"
	EntryTypeAscii    = "ascii"
	EntryTypeDump     = "dump"
	EntryTypeProfile  = "profile"
	EntryTypeTrace    = "trace"
)

// AsciiDir is the name of the hidden directory used by ascii.
const AsciiDir = ".ascii"
