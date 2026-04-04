package log

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/bo/ascii/internal/constants"
	pb "github.com/bo/ascii/proto/logpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

const (
	grpcSocketName       = "grpc.sock"
	maxBufferedEntries   = 1000
	minReconnectInterval = 1 * time.Second
	maxReconnectInterval = 60 * time.Second
	sendTimeout          = 2 * time.Second
)

// conn is the package-level singleton managing the gRPC connection.
var conn = &grpcConn{}

type grpcConn struct {
	once sync.Once

	mu           sync.Mutex
	client       pb.LogServiceClient
	grpcConn     *grpc.ClientConn
	queue        []*pb.LogEntry
	queueHead    int
	queueLen     int
	connected    bool
	reportedDown bool
	processName  string

	notifyCh chan struct{}
	stopCh   chan struct{}
	wg       sync.WaitGroup
}

func grpcSocketPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, constants.AsciiDir, grpcSocketName)
}

// init starts the background transport loop once.
func (c *grpcConn) init() {
	c.queue = make([]*pb.LogEntry, maxBufferedEntries)
	c.queueHead = 0
	c.queueLen = 0
	c.notifyCh = make(chan struct{}, 1)
	c.stopCh = make(chan struct{})
	c.processName = os.Getenv("ASCII_PROCESS_NAME")
	c.wg.Add(1)
	go c.run()
}

func (c *grpcConn) run() {
	defer c.wg.Done()
	retry := minReconnectInterval
	for {
		select {
		case <-c.stopCh:
			c.disconnectLocked()
			return
		default:
		}

		if !c.isConnected() {
			if c.connect() {
				retry = minReconnectInterval
				c.logReconnected()
				continue
			}
			c.logDisconnected()
			select {
			case <-c.stopCh:
				c.disconnectLocked()
				return
			case <-time.After(retry):
			}
			retry *= 2
			if retry > maxReconnectInterval {
				retry = maxReconnectInterval
			}
			continue
		}

		entry := c.pop()
		if entry == nil {
			select {
			case <-c.stopCh:
				c.disconnectLocked()
				return
			case <-c.notifyCh:
			case <-time.After(500 * time.Millisecond):
			}
			continue
		}

		client := c.getClient()
		if client == nil {
			c.pushFront(entry)
			c.markDisconnected()
			continue
		}

		ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
		ctx = metadata.AppendToOutgoingContext(ctx, constants.MetadataKeyProcess, c.processName)
		_, err := client.Send(ctx, entry)
		cancel()
		if err != nil {
			c.pushFront(entry)
			c.markDisconnected()
		}
	}
}

func (c *grpcConn) connect() bool {
	sockPath := grpcSocketPath()
	if _, err := os.Stat(sockPath); err != nil {
		c.markDisconnected()
		return false
	}

	cc, err := grpc.NewClient(
		"unix://"+sockPath,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		c.markDisconnected()
		return false
	}

	c.mu.Lock()
	if c.grpcConn != nil {
		_ = c.grpcConn.Close()
	}
	c.grpcConn = cc
	c.client = pb.NewLogServiceClient(cc)
	c.connected = true
	c.mu.Unlock()
	return true
}

func (c *grpcConn) enqueue(entry *pb.LogEntry) {
	if entry == nil {
		return
	}
	c.mu.Lock()
	if c.queueLen < maxBufferedEntries {
		idx := (c.queueHead + c.queueLen) % maxBufferedEntries
		c.queue[idx] = entry
		c.queueLen++
	} else {
		// full: drop oldest and keep newest
		c.queue[c.queueHead] = entry
		c.queueHead = (c.queueHead + 1) % maxBufferedEntries
	}
	c.mu.Unlock()
	select {
	case c.notifyCh <- struct{}{}:
	default:
	}
}

func (c *grpcConn) pop() *pb.LogEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.queueLen == 0 {
		return nil
	}
	entry := c.queue[c.queueHead]
	c.queue[c.queueHead] = nil
	c.queueHead = (c.queueHead + 1) % maxBufferedEntries
	c.queueLen--
	return entry
}

func (c *grpcConn) pushFront(entry *pb.LogEntry) {
	if entry == nil {
		return
	}
	c.mu.Lock()
	if c.queueLen == maxBufferedEntries {
		// full: drop oldest to make room at front
		c.queue[c.queueHead] = nil
		c.queueHead = (c.queueHead + 1) % maxBufferedEntries
		c.queueLen--
	}
	c.queueHead = (c.queueHead - 1 + maxBufferedEntries) % maxBufferedEntries
	c.queue[c.queueHead] = entry
	c.queueLen++
	c.mu.Unlock()
}

func (c *grpcConn) markDisconnected() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.grpcConn != nil {
		_ = c.grpcConn.Close()
	}
	c.grpcConn = nil
	c.client = nil
	c.connected = false
}

func (c *grpcConn) disconnectLocked() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.grpcConn != nil {
		_ = c.grpcConn.Close()
	}
	c.grpcConn = nil
	c.client = nil
	c.connected = false
}

func (c *grpcConn) getClient() pb.LogServiceClient {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.client
}

func (c *grpcConn) isConnected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected && c.client != nil
}

func (c *grpcConn) close() {
	c.once.Do(c.init)
	select {
	case <-c.stopCh:
		return
	default:
		close(c.stopCh)
	}
	c.wg.Wait()
}

func (c *grpcConn) logDisconnected() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reportedDown {
		return
	}
	c.reportedDown = true
	if f := ensureFallbackFile(); f != nil {
		fmt.Fprintf(f, "%s [WARN] ascii log transport disconnected; writing to fallback log\n",
			time.Now().Format(constants.TimestampFormatMillis))
	}
}

func (c *grpcConn) logReconnected() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.reportedDown {
		return
	}
	c.reportedDown = false
	if f := ensureFallbackFile(); f != nil {
		fmt.Fprintf(f, "%s [INFO] ascii log transport reconnected\n",
			time.Now().Format(constants.TimestampFormatMillis))
	}
}

func ensureConn() {
	conn.once.Do(conn.init)
}
