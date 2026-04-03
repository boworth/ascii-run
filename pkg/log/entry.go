package log

import (
	"encoding/json"
	"fmt"
	"time"

	pb "github.com/bo/ascii/proto/logpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Entry is the fluent builder for a log entry.
type Entry struct {
	logger    *Logger
	level     pb.Level
	msg       string
	fields    []*pb.Field
	source    *pb.SourceLocation
	entryType pb.EntryType
	time      time.Time
}

func newEntry(l *Logger, level pb.Level, msg string, file string, line int, fn string) *Entry {
	return &Entry{
		logger: l,
		level:  level,
		msg:    msg,
		source: &pb.SourceLocation{
			File: file,
			Line: int32(line),
			Func: fn,
		},
		entryType: pb.EntryType_STANDARD,
		time:      time.Now(),
	}
}

// Str adds a string field.
func (e *Entry) Str(key, val string) *Entry {
	e.fields = append(e.fields, &pb.Field{Key: key, Value: val})
	return e
}

// Int adds an integer field.
func (e *Entry) Int(key string, val int) *Entry {
	e.fields = append(e.fields, &pb.Field{Key: key, Value: fmt.Sprintf("%d", val)})
	return e
}

// Int64 adds an int64 field.
func (e *Entry) Int64(key string, val int64) *Entry {
	e.fields = append(e.fields, &pb.Field{Key: key, Value: fmt.Sprintf("%d", val)})
	return e
}

// Float adds a float64 field.
func (e *Entry) Float(key string, val float64) *Entry {
	e.fields = append(e.fields, &pb.Field{Key: key, Value: fmt.Sprintf("%g", val)})
	return e
}

// Bool adds a boolean field.
func (e *Entry) Bool(key string, val bool) *Entry {
	e.fields = append(e.fields, &pb.Field{Key: key, Value: fmt.Sprintf("%t", val)})
	return e
}

// Dur adds a duration field.
func (e *Entry) Dur(key string, val time.Duration) *Entry {
	e.fields = append(e.fields, &pb.Field{Key: key, Value: val.String()})
	return e
}

// Err adds an error field.
func (e *Entry) Err(err error) *Entry {
	if err != nil {
		e.fields = append(e.fields, &pb.Field{Key: "error", Value: err.Error()})
	}
	return e
}

// Any adds a field with JSON-encoded value.
func (e *Entry) Any(key string, val any) *Entry {
	data, err := json.Marshal(val)
	if err != nil {
		e.fields = append(e.fields, &pb.Field{Key: key, Value: fmt.Sprintf("%v", val)})
	} else {
		e.fields = append(e.fields, &pb.Field{Key: key, Value: string(data)})
	}
	return e
}

// Send dispatches the entry. Fire-and-forget.
func (e *Entry) Send() {
	entry := &pb.LogEntry{
		Time:      timestamppb.New(e.time),
		Level:     e.level,
		Type:      e.entryType,
		Component: e.logger.component,
		Message:   e.msg,
		Fields:    e.fields,
		Source:    e.source,
	}
	e.logger.send(entry)
}
