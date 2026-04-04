package delve

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bo/ascii/internal/constants"
)

const (
	dlvSocketTimeout      = 10 * time.Second
	dlvSocketPollInterval = 50 * time.Millisecond
	dlvReadyDelay         = 100 * time.Millisecond
	defaultMaxVarRecurse  = 1
	defaultMaxStringLen   = 256
	defaultMaxArrayValues = 64
	defaultMaxStructFields = -1
)

// LoadConfig mirrors Delve's api.LoadConfig for controlling variable loading.
type LoadConfig struct {
	FollowPointers     bool `json:"followPointers"`
	MaxVariableRecurse int  `json:"maxVariableRecurse"`
	MaxStringLen       int  `json:"maxStringLen"`
	MaxArrayValues     int  `json:"maxArrayValues"`
	MaxStructFields    int  `json:"maxStructFields"`
}

// DefaultLoadConfig returns sane defaults for reading function args/returns.
func DefaultLoadConfig() *LoadConfig {
	return &LoadConfig{
		FollowPointers:     true,
		MaxVariableRecurse: defaultMaxVarRecurse,
		MaxStringLen:       defaultMaxStringLen,
		MaxArrayValues:     defaultMaxArrayValues,
		MaxStructFields:    defaultMaxStructFields,
	}
}

// Breakpoint mirrors the subset of Delve's api.Breakpoint we need.
type Breakpoint struct {
	ID          int               `json:"id"`
	Name        string            `json:"name"`
	File        string            `json:"file"`
	Line        int               `json:"line"`
	FunctionName string           `json:"functionName"`
	Tracepoint  bool              `json:"tracepoint"`
	TraceReturn bool              `json:"traceReturn"`
	Goroutine   bool              `json:"goroutine"`
	Stacktrace  int               `json:"stacktrace"`
	LoadArgs    *LoadConfig       `json:"loadArgs,omitempty"`
	LoadLocals  *LoadConfig       `json:"loadLocals,omitempty"`
	HitCount    map[string]uint64 `json:"hitCount,omitempty"`
	TotalHitCount uint64          `json:"totalHitCount"`
}

// Variable mirrors Delve's api.Variable (subset).
type Variable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Type  string `json:"type"`
	Kind  int    `json:"kind"`
}

// Goroutine mirrors Delve's api.Goroutine (subset).
type Goroutine struct {
	ID          int64  `json:"id"`
	CurrentLoc  Location `json:"currentLoc"`
	Status      int    `json:"status"`
}

// Location mirrors Delve's api.Location (subset).
type Location struct {
	PC       uint64 `json:"pc"`
	File     string `json:"file"`
	Line     int    `json:"line"`
	Function *Function `json:"function,omitempty"`
}

// Function mirrors Delve's api.Function (subset).
type Function struct {
	Name string `json:"name_"`
}

// Thread mirrors Delve's api.Thread (subset).
type Thread struct {
	ID          int       `json:"id"`
	GoroutineID int64     `json:"goroutineID"`
	Function    *Function `json:"function,omitempty"`
	File        string    `json:"file"`
	Line        int       `json:"line"`
	Breakpoint  *Breakpoint `json:"breakPoint,omitempty"`
	ReturnValues []Variable `json:"ReturnValues,omitempty"`
}

// DebuggerState mirrors Delve's api.DebuggerState (subset).
type DebuggerState struct {
	CurrentThread *Thread    `json:"currentThread"`
	Goroutine     *Goroutine `json:"currentGoroutine"`
	Threads       []Thread   `json:"threads"`
	Exited        bool       `json:"exited"`
	ExitStatus    int        `json:"exitStatus"`
}

// Tracepoint is our tracked tracepoint state.
type Tracepoint struct {
	ID       int
	FuncName string
	HitCount uint64
}

// TraceEvent is emitted when a tracepoint fires.
type TraceEvent struct {
	Time       time.Time
	FuncName   string
	GoroutineID int64
	Args       []NamedValue
	ReturnVals []NamedValue
	HitCount   uint64
}

// NamedValue is a captured variable name/value/type triple.
type NamedValue struct {
	Name  string
	Value string
	Type  string
}

// Client wraps a JSON-RPC connection to a Delve headless server.
type Client struct {
	sockPath  string
	conn      net.Conn
	seq       atomic.Int64
	mu        sync.Mutex
	dec       *json.Decoder
	enc       *json.Encoder

	dlvCmd    *exec.Cmd
	targetPID int

	traceMu     sync.Mutex
	tracepoints map[int]*Tracepoint
	onTrace     func(TraceEvent)
	stopCh      chan struct{}
	stopped     atomic.Bool
}

type jsonRPCRequest struct {
	Method string        `json:"method"`
	Params []interface{} `json:"params"`
	ID     int64         `json:"id"`
}

type jsonRPCResponse struct {
	ID     int64            `json:"id"`
	Result json.RawMessage  `json:"result"`
	Error  *jsonRPCError    `json:"error,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// StartSession launches a binary under Delve in headless mode and returns a connected client.
// The binary must be a direct path (not a shell/make command) built with debug symbols.
func StartSession(name, binaryPath string, args []string, workDir string, env []string) (*Client, error) {
	dlvPath, err := exec.LookPath("dlv")
	if err != nil {
		return nil, fmt.Errorf("dlv not installed: go install github.com/go-delve/delve/cmd/dlv@latest")
	}

	home, _ := os.UserHomeDir()
	sockPath := filepath.Join(home, constants.AsciiDir, fmt.Sprintf("delve-%s.sock", name))

	// clean up stale socket
	os.Remove(sockPath)

	dlvArgs := []string{
		"exec", binaryPath,
		"--headless",
		"--api-version=2",
		"--accept-multiclient",
		"--listen=unix:" + sockPath,
		"--continue",
	}
	if len(args) > 0 {
		dlvArgs = append(dlvArgs, "--")
		dlvArgs = append(dlvArgs, args...)
	}

	cmd := exec.Command(dlvPath, dlvArgs...)
	cmd.Dir = workDir
	cmd.Env = env
	cmd.Stdout = os.Stdout // let dlv output flow for debugging
	cmd.Stderr = os.Stderr

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting dlv: %w", err)
	}

	// wait for socket to appear
	deadline := time.Now().Add(dlvSocketTimeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(sockPath); err == nil {
			break
		}
		time.Sleep(dlvSocketPollInterval)
	}
	if _, err := os.Stat(sockPath); err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return nil, fmt.Errorf("dlv socket did not appear at %s within timeout", sockPath)
	}

	// small delay for dlv to be ready to accept
	time.Sleep(dlvReadyDelay)

	conn, err := net.Dial("unix", sockPath)
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return nil, fmt.Errorf("connecting to dlv socket: %w", err)
	}

	c := &Client{
		sockPath:    sockPath,
		conn:        conn,
		dec:         json.NewDecoder(conn),
		enc:         json.NewEncoder(conn),
		dlvCmd:      cmd,
		tracepoints: make(map[int]*Tracepoint),
		stopCh:      make(chan struct{}),
	}

	// get the target process PID
	pid, err := c.getProcessPID()
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("getting target PID: %w", err)
	}
	c.targetPID = pid

	return c, nil
}

// TargetPID returns the PID of the debugged process (not the dlv process).
func (c *Client) TargetPID() int {
	return c.targetPID
}

// DlvCmd returns the underlying dlv exec.Cmd for process management.
func (c *Client) DlvCmd() *exec.Cmd {
	return c.dlvCmd
}

// OnTrace sets the callback for tracepoint events.
func (c *Client) OnTrace(fn func(TraceEvent)) {
	c.traceMu.Lock()
	c.onTrace = fn
	c.traceMu.Unlock()
}

// call sends a JSON-RPC request and returns the raw result.
func (c *Client) call(method string, params interface{}) (json.RawMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	id := c.seq.Add(1)
	req := jsonRPCRequest{
		Method: method,
		Params: []interface{}{params},
		ID:     id,
	}

	if err := c.enc.Encode(req); err != nil {
		return nil, fmt.Errorf("sending rpc %s: %w", method, err)
	}

	var resp jsonRPCResponse
	if err := c.dec.Decode(&resp); err != nil {
		return nil, fmt.Errorf("reading rpc response for %s: %w", method, err)
	}

	if resp.Error != nil {
		return nil, fmt.Errorf("rpc %s: %s", method, resp.Error.Message)
	}

	return resp.Result, nil
}

func (c *Client) getProcessPID() (int, error) {
	result, err := c.call("RPCServer.ProcessPid", struct{}{})
	if err != nil {
		return 0, err
	}
	var out struct {
		Pid int `json:"Pid"`
	}
	if err := json.Unmarshal(result, &out); err != nil {
		return 0, err
	}
	return out.Pid, nil
}

// SetTracepoint creates a tracepoint on the named function.
// The function name should be fully qualified (e.g. "main.HandleOrder" or "github.com/foo/bar.Func").
func (c *Client) SetTracepoint(funcName string) (*Tracepoint, error) {
	loadCfg := DefaultLoadConfig()

	params := struct {
		Breakpoint Breakpoint `json:"Breakpoint"`
	}{
		Breakpoint: Breakpoint{
			FunctionName: funcName,
			Tracepoint:   true,
			TraceReturn:  true,
			Goroutine:    true,
			Stacktrace:   0,
			LoadArgs:     loadCfg,
			LoadLocals:   loadCfg,
		},
	}

	result, err := c.call("RPCServer.CreateBreakpoint", params)
	if err != nil {
		return nil, err
	}

	var out struct {
		Breakpoint Breakpoint `json:"Breakpoint"`
	}
	if err := json.Unmarshal(result, &out); err != nil {
		return nil, fmt.Errorf("parsing breakpoint response: %w", err)
	}

	tp := &Tracepoint{
		ID:       out.Breakpoint.ID,
		FuncName: out.Breakpoint.FunctionName,
	}

	c.traceMu.Lock()
	c.tracepoints[tp.ID] = tp
	c.traceMu.Unlock()

	return tp, nil
}

// ListTracepoints returns all active tracepoints.
func (c *Client) ListTracepoints() ([]*Tracepoint, error) {
	result, err := c.call("RPCServer.ListBreakpoints", struct {
		All bool `json:"All"`
	}{All: true})
	if err != nil {
		return nil, err
	}

	var out struct {
		Breakpoints []Breakpoint `json:"Breakpoints"`
	}
	if err := json.Unmarshal(result, &out); err != nil {
		return nil, err
	}

	var tps []*Tracepoint
	for _, bp := range out.Breakpoints {
		if !bp.Tracepoint {
			continue
		}
		tps = append(tps, &Tracepoint{
			ID:       bp.ID,
			FuncName: bp.FunctionName,
			HitCount: bp.TotalHitCount,
		})
	}
	return tps, nil
}

// ClearTracepoint removes a tracepoint by ID. Pass -1 to clear all.
func (c *Client) ClearTracepoint(id int) error {
	if id == -1 {
		tps, err := c.ListTracepoints()
		if err != nil {
			return err
		}
		for _, tp := range tps {
			if err := c.clearOne(tp.ID); err != nil {
				return err
			}
		}
		return nil
	}
	return c.clearOne(id)
}

func (c *Client) clearOne(id int) error {
	_, err := c.call("RPCServer.ClearBreakpoint", struct {
		Id int `json:"Id"`
	}{Id: id})
	if err != nil {
		return err
	}
	c.traceMu.Lock()
	delete(c.tracepoints, id)
	c.traceMu.Unlock()
	return nil
}

// RunEventLoop starts the continue/read loop. Blocks until the process exits or Close is called.
// When a tracepoint fires, it reads args/returns and calls the onTrace callback.
func (c *Client) RunEventLoop() error {
	for {
		select {
		case <-c.stopCh:
			return nil
		default:
		}

		// Command("continue") blocks until a breakpoint/tracepoint hits or process exits
		state, err := c.sendCommand("continue")
		if err != nil {
			if c.stopped.Load() {
				return nil
			}
			return fmt.Errorf("continue: %w", err)
		}

		if state.Exited {
			return nil
		}

		// check if this is a tracepoint hit
		if state.CurrentThread != nil && state.CurrentThread.Breakpoint != nil {
			bp := state.CurrentThread.Breakpoint
			if bp.Tracepoint {
				c.handleTraceHit(state)
			}
		}
	}
}

func (c *Client) sendCommand(name string) (*DebuggerState, error) {
	params := struct {
		Name string `json:"name"`
	}{Name: name}

	result, err := c.call("RPCServer.Command", params)
	if err != nil {
		return nil, err
	}

	var out struct {
		State DebuggerState `json:"State"`
	}
	if err := json.Unmarshal(result, &out); err != nil {
		return nil, err
	}
	return &out.State, nil
}

func (c *Client) handleTraceHit(state *DebuggerState) {
	c.traceMu.Lock()
	fn := c.onTrace
	c.traceMu.Unlock()
	if fn == nil {
		return
	}

	thread := state.CurrentThread
	bp := thread.Breakpoint

	ev := TraceEvent{
		Time:     time.Now(),
		FuncName: bp.FunctionName,
		HitCount: bp.TotalHitCount,
	}

	if state.Goroutine != nil {
		ev.GoroutineID = state.Goroutine.ID
	}

	// read function arguments
	args, err := c.listFunctionArgs(state)
	if err == nil {
		for _, v := range args {
			ev.Args = append(ev.Args, NamedValue{
				Name:  v.Name,
				Value: v.Value,
				Type:  v.Type,
			})
		}
	}

	// return values come on the thread when TraceReturn is set
	for _, v := range thread.ReturnValues {
		ev.ReturnVals = append(ev.ReturnVals, NamedValue{
			Name:  v.Name,
			Value: v.Value,
			Type:  v.Type,
		})
	}

	fn(ev)
}

func (c *Client) listFunctionArgs(state *DebuggerState) ([]Variable, error) {
	goroutineID := int64(-1)
	if state.Goroutine != nil {
		goroutineID = state.Goroutine.ID
	}

	params := struct {
		Scope struct {
			GoroutineID  int64 `json:"GoroutineID"`
			Frame        int   `json:"Frame"`
			DeferredCall int   `json:"DeferredCall"`
		} `json:"Scope"`
		Cfg LoadConfig `json:"Cfg"`
	}{}
	params.Scope.GoroutineID = goroutineID
	params.Scope.Frame = 0
	params.Scope.DeferredCall = 0
	cfg := DefaultLoadConfig()
	params.Cfg = *cfg

	result, err := c.call("RPCServer.ListFunctionArgs", params)
	if err != nil {
		return nil, err
	}

	var out struct {
		Args []Variable `json:"Args"`
	}
	if err := json.Unmarshal(result, &out); err != nil {
		return nil, err
	}
	return out.Args, nil
}

// Close stops the event loop, detaches from the process, and cleans up.
func (c *Client) Close() error {
	c.stopped.Store(true)
	select {
	case <-c.stopCh:
	default:
		close(c.stopCh)
	}

	// try graceful detach — tells dlv to let the process continue and exit
	c.call("RPCServer.Detach", struct {
		Kill bool `json:"Kill"`
	}{Kill: true})

	if c.conn != nil {
		c.conn.Close()
	}

	// clean up dlv process
	if c.dlvCmd != nil && c.dlvCmd.Process != nil {
		c.dlvCmd.Process.Kill()
		c.dlvCmd.Wait()
	}

	// remove socket
	os.Remove(c.sockPath)

	return nil
}
