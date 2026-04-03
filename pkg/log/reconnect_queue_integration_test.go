package log

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/bo/ascii/proto/logpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type captureLogService struct {
	pb.UnimplementedLogServiceServer
	received *atomic.Int64
}

func (s *captureLogService) Send(ctx context.Context, _ *pb.LogEntry) (*pb.SendResponse, error) {
	_ = metadata.ValueFromIncomingContext(ctx, "x-ascii-process")
	s.received.Add(1)
	return &pb.SendResponse{}, nil
}

func TestGRPCConnOfflineReconnectQueueDrain(t *testing.T) {
	oldHome := os.Getenv("HOME")
	oldProc := os.Getenv("ASCII_PROCESS_NAME")
	t.Cleanup(func() {
		_ = os.Setenv("HOME", oldHome)
		_ = os.Setenv("ASCII_PROCESS_NAME", oldProc)
	})

	home := t.TempDir()
	if err := os.Setenv("HOME", home); err != nil {
		t.Fatalf("set HOME: %v", err)
	}
	if err := os.Setenv("ASCII_PROCESS_NAME", "svc"); err != nil {
		t.Fatalf("set ASCII_PROCESS_NAME: %v", err)
	}

	sockPath := filepath.Join(home, ".ascii", grpcSocketName)
	if err := os.MkdirAll(filepath.Dir(sockPath), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	var total atomic.Int64
	var serverMu sync.Mutex
	var stopServer func()

	startServer := func() {
		serverMu.Lock()
		defer serverMu.Unlock()
		_ = os.Remove(sockPath)
		lis, err := net.Listen("unix", sockPath)
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		g := grpc.NewServer()
		pb.RegisterLogServiceServer(g, &captureLogService{received: &total})
		go g.Serve(lis)
		stopServer = func() {
			g.Stop()
			_ = lis.Close()
			_ = os.Remove(sockPath)
		}
	}

	stopServerIfAny := func() {
		serverMu.Lock()
		defer serverMu.Unlock()
		if stopServer != nil {
			stopServer()
			stopServer = nil
		}
	}

	c := &grpcConn{}
	c.once.Do(c.init)
	defer c.close()
	defer stopServerIfAny()

	// enqueue while server is offline
	for i := 0; i < 3; i++ {
		c.enqueue(&pb.LogEntry{Time: timestamppb.Now(), Level: pb.Level_INFO, Type: pb.EntryType_STANDARD, Message: "offline-a"})
	}

	startServer()
	waitForCount(t, &total, 3, 8*time.Second)

	// go offline again and enqueue more
	stopServerIfAny()
	for i := 0; i < 2; i++ {
		c.enqueue(&pb.LogEntry{Time: timestamppb.Now(), Level: pb.Level_WARN, Type: pb.EntryType_STANDARD, Message: "offline-b"})
	}

	startServer()
	waitForCount(t, &total, 5, 8*time.Second)

	// eventually queue should drain to zero
	deadline := time.Now().Add(2 * time.Second)
	for {
		c.mu.Lock()
		qlen := c.queueLen
		c.mu.Unlock()
		if qlen == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected queue drain, remaining=%d", qlen)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func waitForCount(t *testing.T, got *atomic.Int64, want int64, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if got.Load() >= want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for count %d (got %d)", want, got.Load())
		}
		time.Sleep(20 * time.Millisecond)
	}
}
