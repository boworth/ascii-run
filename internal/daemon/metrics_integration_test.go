package daemon

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/bo/ascii/internal/config"
	pb "github.com/bo/ascii/proto/logpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestMetricsReflectRouteAndWorkerCounters(t *testing.T) {
	cfg := &config.Config{Processes: map[string]*config.ProcessConfig{
		"svc": {},
	}}
	d := New("/tmp/ascii.yaml", cfg)

	d.mu.Lock()
	d.runIDs["svc"] = "run-1"
	d.mu.Unlock()

	d.ingestor.Start()
	defer d.ingestor.Stop()

	d.RouteLog(0, "svc", &pb.LogEntry{
		Time:      timestamppb.New(time.Now()),
		Level:     pb.Level_INFO,
		Type:      pb.EntryType_STANDARD,
		Component: "svc/main",
		Message:   "hello",
	})

	// unknown sender should increment unknown counter
	d.RouteLog(0, "missing", &pb.LogEntry{
		Time:      timestamppb.New(time.Now()),
		Level:     pb.Level_ERROR,
		Type:      pb.EntryType_STANDARD,
		Component: "svc/main",
		Message:   "dropped",
	})

	// allow worker flush tick
	time.Sleep(150 * time.Millisecond)

	resp := d.cmdMetrics()
	if !resp.OK {
		t.Fatalf("metrics response not OK: %+v", resp)
	}

	blob, _ := json.Marshal(resp.Data)
	var m struct {
		Route struct {
			Received int64 `json:"received"`
			Routed   int64 `json:"routed"`
			Unknown  int64 `json:"unknown"`
		} `json:"route"`
		Worker struct {
			Received int64 `json:"Received"`
			Dropped  int64 `json:"Dropped"`
			Flushed  int64 `json:"Flushed"`
			Errors   int64 `json:"Errors"`
		} `json:"worker"`
	}
	if err := json.Unmarshal(blob, &m); err != nil {
		t.Fatalf("decode metrics: %v", err)
	}

	if m.Route.Received != 2 {
		t.Fatalf("expected route.received=2, got %d", m.Route.Received)
	}
	if m.Route.Routed != 1 {
		t.Fatalf("expected route.routed=1, got %d", m.Route.Routed)
	}
	if m.Route.Unknown != 1 {
		t.Fatalf("expected route.unknown=1, got %d", m.Route.Unknown)
	}

	if m.Worker.Received != 1 {
		t.Fatalf("expected worker.received=1, got %d", m.Worker.Received)
	}
	if m.Worker.Dropped != 0 {
		t.Fatalf("expected worker.dropped=0, got %d", m.Worker.Dropped)
	}
	if m.Worker.Errors != 0 {
		t.Fatalf("expected worker.errors=0, got %d", m.Worker.Errors)
	}
	if m.Worker.Flushed < 1 {
		t.Fatalf("expected worker.flushed>=1, got %d", m.Worker.Flushed)
	}
}
