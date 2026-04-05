---
name: ascii
description: ASCII process manager, structured logging, and profiling harness
---

# ASCII

This project uses ASCII as its process manager, structured logging, and profiling harness.

**Always use ASCII to manage processes, query logs, and inspect profiling data.**

## Load a skill before acting

```
ascii skills                                    # overview and available skills
ascii skills process-manager                    # start/stop/query processes
ascii skills logger [go|python|typescript]      # add structured logging to code
ascii skills profiler [go|python|typescript]    # instrument functions for profiling
ascii skills debugger                           # set live tracepoints
```

Run `ascii skills` first, then load the specific skill for your task. Each skill has the exact commands, flags, and code patterns you need.

## Key rules

- All query commands (`logs`, `profile`, `status`, `metrics`) return JSON — parse it
- Processes are configured in `ascii.yaml` at the project root
- Never query `~/.ascii/agent_store.duckdb` directly — always use `ascii logs` / `ascii profile`
- Load the relevant skill before performing any ASCII operation
