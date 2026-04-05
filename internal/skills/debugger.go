package skills

const debugger = `# Skill: Debugger

Use this skill to set live tracepoints on running Go processes via Delve.

## Start a process in debug mode

` + "```" + `
ascii run --debug myservice
` + "```" + `

This launches the process under Delve's headless server. The daemon connects via JSON-RPC.

The binary must be built with debug symbols (no ` + "`-ldflags '-s -w'`" + `). The run command in ascii.yaml must point to a direct binary path, not a make command.

## Set a tracepoint

` + "```" + `
ascii trace set myservice main.HandleOrder
ascii trace set myservice mypackage.ProcessBatch
` + "```" + `

Tracepoints log function entry without stopping execution. Each hit captures:
- Function arguments and their values
- Return values
- Goroutine ID
- Hit count

## List active tracepoints

` + "```" + `
ascii trace list myservice
` + "```" + `

Shows id, function name, and hit count for each active tracepoint.

## Clear tracepoints

` + "```" + `
ascii trace clear myservice        # clear all
ascii trace clear myservice 1      # clear by id
` + "```" + `

## Query trace data

Trace entries are persisted to DuckDB like all other log entries. Query them:

` + "```" + `
ascii logs myservice --component delve                  # all trace events
ascii logs myservice --search "trace: HandleOrder"      # specific function
ascii logs myservice --component delve --last 5m        # recent traces
` + "```" + `

Trace entries have:
- component: ` + "`delve`" + `
- level: ` + "`debug`" + `
- entry_type: ` + "`trace`" + `
- fields: ` + "`arg.*`" + ` (arguments), ` + "`ret.*`" + ` (return values), ` + "`goroutine`" + `, ` + "`hit_count`" + `

Drill into a specific trace pattern:

` + "```" + `
ascii logs myservice --inspect <dedup_key>   # see all hits for one function
ascii logs myservice --around <dedup_key>    # what else was happening at that time
` + "```" + `

## Workflow: trace a performance issue

1. ` + "`ascii run --debug myservice`" + `
2. ` + "`ascii trace set myservice main.SlowFunction`" + `
3. Exercise the code path (make requests, run the workload)
4. ` + "`ascii trace list myservice`" + ` — check hit counts
5. ` + "`ascii logs myservice --component delve`" + ` — inspect captured args/returns
6. ` + "`ascii profile myservice --func SlowFunction`" + ` — correlate with profiling data
7. ` + "`ascii trace clear myservice`" + ` — clean up when done

## Limitations

- Go only (Delve is a Go debugger)
- Debug mode has performance overhead — not for production
- Must start with ` + "`--debug`" + ` flag; cannot attach to an already-running process
- Run command must be a direct binary path (not ` + "`make run`" + `)
`
