package skills

const loggerGo = `# Skill: Go Logger

Use this skill to add structured logging to a Go service running under ASCII.

## Install

` + "```" + `
go get github.com/bo/ascii/pkg/log
` + "```" + `

## Create a logger

Add one logger per package at package level:

` + "```go" + `
package mypackage

import "github.com/bo/ascii/pkg/log"

var logger = log.NewLogger()  // component auto-detected as "myproject/mypackage"
` + "```" + `

To set the component name explicitly:

` + "```go" + `
var logger = log.NewLogger("http")
` + "```" + `

## Log at the right level

` + "```go" + `
logger.Debug("cache lookup").Str("key", key).Send()           // trace-level detail
logger.Info("order filled").Str("symbol", sym).Send()          // normal operations
logger.Warn("slow query").Dur("latency", elapsed).Send()       // something to watch
logger.Error("connection failed").Err(err).Send()              // something broke
` + "```" + `

Always call ` + "`.Send()`" + ` at the end. Without it, the entry is silently dropped.

## Attach structured fields

Chain any combination before ` + "`.Send()`" + `:

` + "```go" + `
logger.Info("order filled").
    Str("symbol", "AAPL").       // string
    Int("qty", 100).             // int
    Int64("offset", cursor).     // int64
    Float("price", 187.50).      // float64
    Bool("retry", true).         // bool
    Dur("latency", elapsed).     // time.Duration
    Err(err).                    // error (key is "error")
    Any("tags", []string{...}).  // any value, JSON-encoded
    Send()
` + "```" + `

## Render a display block in the TUI

` + "```go" + `
logger.ASCII("╔══════════════╗\n║  STATUS: OK  ║\n╚══════════════╝")
` + "```" + `

These only appear in the TUI. They are dropped when the daemon is not running.

## Dump data for backend inspection

` + "```go" + `
logger.Dump("state snapshot", map[string]any{
    "orders": len(orders),
    "positions": positions,
})
` + "```" + `

Dumps are backend-only. Silently dropped when offline.

## Shut down cleanly

` + "```go" + `
func main() {
    defer log.Close()
    // ...
}
` + "```" + `

This flushes the profiler, drains the send queue, and closes the gRPC connection.

## What happens under the hood

- Logger connects lazily to the daemon via gRPC unix socket
- STANDARD entries queue during disconnection and drain on reconnect
- ASCII and DUMP entries are dropped when disconnected
- Falls back to ~/.ascii/logs/<process>.log when daemon is unreachable
- The daemon sets ASCII_PROCESS_NAME automatically — no manual config needed
`
