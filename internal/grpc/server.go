package grpc

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"

	"github.com/bo/ascii/internal/constants"
	pb "github.com/bo/ascii/proto/logpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

const (
	GRPCSocketName = "grpc.sock"
)

// GRPCSocketPath returns the path to the gRPC unix socket.
func GRPCSocketPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, constants.AsciiDir, GRPCSocketName)
}

// LogRouter receives structured log entries and routes them to the correct process.
type LogRouter interface {
	RouteLog(pid int, processName string, entry *pb.LogEntry)
}

// Server is the gRPC log ingestion server.
type Server struct {
	pb.UnimplementedLogServiceServer
	router   LogRouter
	server   *grpc.Server
	listener net.Listener
	mu       sync.Mutex
}

// New creates a new gRPC log server.
func New(router LogRouter) *Server {
	return &Server{
		router: router,
	}
}

// Listen binds the gRPC unix socket and registers the server.
// Call Serve() in a goroutine after Listen succeeds.
func (s *Server) Listen() error {
	sockPath := GRPCSocketPath()
	os.Remove(sockPath) // clean stale

	listener, err := net.Listen("unix", sockPath)
	if err != nil {
		return fmt.Errorf("grpc listen: %w", err)
	}

	s.mu.Lock()
	s.listener = listener
	s.server = grpc.NewServer(grpc.Creds(insecure.NewCredentials()))
	pb.RegisterLogServiceServer(s.server, s)
	s.mu.Unlock()

	fmt.Fprintf(os.Stderr, "ascii grpc server listening on %s\n", sockPath)
	return nil
}

// Serve starts accepting connections on the bound listener.
// Blocks until the server is stopped. Must call Listen() first.
func (s *Server) Serve() error {
	s.mu.Lock()
	srv := s.server
	lis := s.listener
	s.mu.Unlock()
	if srv == nil || lis == nil {
		return fmt.Errorf("grpc server: Listen() not called")
	}
	return srv.Serve(lis)
}

// Start listens on the gRPC unix socket and serves. Blocks until stopped.
func (s *Server) Start() error {
	if err := s.Listen(); err != nil {
		return err
	}
	return s.Serve()
}

// Stop gracefully stops the gRPC server.
func (s *Server) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.server != nil {
		s.server.GracefulStop()
	}
	sockPath := GRPCSocketPath()
	os.Remove(sockPath)
}

// Send implements the LogService.Send RPC.
func (s *Server) Send(ctx context.Context, entry *pb.LogEntry) (*pb.SendResponse, error) {
	processName := processFromContext(ctx)
	s.router.RouteLog(0, processName, entry)
	return &pb.SendResponse{}, nil
}

func processFromContext(ctx context.Context) string {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return ""
	}
	vals := md.Get(constants.MetadataKeyProcess)
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}
