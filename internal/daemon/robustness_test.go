package daemon

import (
	"testing"
	"time"

	"github.com/bo/ascii/internal/config"
	pb "github.com/bo/ascii/proto/logpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestShutdownIsIdempotent(t *testing.T) {
	cfg := &config.Config{Processes: map[string]*config.ProcessConfig{}}
	d := New("/tmp/ascii.yaml", cfg)

	// Must not panic on repeated calls.
	d.Shutdown()
	d.Shutdown()
}

func TestRouteLogHandlesNilFieldsSafely(t *testing.T) {
	cfg := &config.Config{Processes: map[string]*config.ProcessConfig{
		"svc": {},
	}}
	d := New("/tmp/ascii.yaml", cfg)
	d.mu.Lock()
	d.runIDs["svc"] = "run-robust"
	d.mu.Unlock()

	d.ingestor.Start()
	defer d.ingestor.Stop()

	d.RouteLog(0, "svc", &pb.LogEntry{
		Time:      timestamppb.New(time.Now()),
		Level:     pb.Level_INFO,
		Type:      pb.EntryType_STANDARD,
		Component: "svc/main",
		Message:   "hello",
		Fields: []*pb.Field{
			nil,
			{Key: "ok", Value: "1"},
		},
	})

	if got := d.routeRouted.Load(); got != 1 {
		t.Fatalf("expected routed counter=1, got %d", got)
	}
}
