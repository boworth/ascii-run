# Daemon Robustness Hardening v1

Status: completed for current phase.

## Hardening changes

1. **Idempotent shutdown**
   - `Daemon.Shutdown()` is protected with `sync.Once`.
   - Prevents double-close panic on repeated shutdown triggers.

2. **Safer route decoding**
   - `RouteLog` now tolerates nil field entries in protobuf field list.
   - Avoids panic on malformed/partial field payloads.

3. **Run-store lifecycle error handling**
   - `cmdRun`/`cmdRestart` now fail fast when `BeginRun` fails.
   - On run-store init failure after process start, daemon stops process and rolls back pid/run indexes.
   - `cmdStop` now reports error if process stop succeeded but run-store finalization failed.

## Validation

- `internal/daemon/robustness_test.go`
  - idempotent shutdown behavior
  - nil-field routing safety
- full `go test ./...` pass.
