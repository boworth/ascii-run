package skills

var pipe = "|"

var processManager = `# Skill: Process Manager

Use this skill to start, stop, monitor, and query processes managed by ASCII.

## Configure a process

Add it to ` + "`ascii.yaml`" + ` at the project root:

` + "```yaml" + `
processes:
  myservice:
    path: /path/to/project       # must contain a Makefile
    lang: go                     # auto-detected: go, python, typescript, cpp
    build: make build
    run: make run
    restart: false               # auto-restart on crash
    restart_max: 3
    restart_backoff: 5s
    stop_timeout: 2m
    env:
      DB_HOST: localhost
    args:                        # named arg profiles
      debug:
        verbose: "true"
        log_level: debug
` + "```" + `

Or auto-detect: ` + "`ascii add /path/to/project`" + `

## Start a process

` + "```" + `
ascii run myservice                    # default
ascii run myservice debug              # with arg profile
ascii run myservice -- --port 9090     # with extra args
ascii run --debug myservice            # under Delve debugger
` + "```" + `

## Stop or restart

` + "```" + `
ascii stop myservice
ascii restart myservice
` + "```" + `

## Check status of all processes

` + "```" + `
ascii status
` + "```" + `

Parse the JSON output. Each process has: name, state, pid, lang, started_at.

## Check ingestion health

` + "```" + `
ascii metrics
` + "```" + `

Look at route.received vs route.routed (should match), worker.dropped (should be 0), duckdb.errors (should be 0).

## Query logs

Default query — returns aggregated dedup groups, most frequent first:

` + "```" + `
ascii logs myservice
` + "```" + `

**Filter to what matters:**

` + "```" + `
ascii logs myservice --level error,warn          # errors and warnings only
ascii logs myservice --component myservice/http  # specific component
ascii logs myservice --func handleRequest        # specific function
ascii logs myservice --search timeout            # keyword search
ascii logs myservice --last 5m                   # recent only
ascii logs myservice --limit 10                  # cap results
` + "```" + `

**Drill into a specific issue** — use the dedup_key from aggregated results:

` + "```" + `
ascii logs myservice --inspect <dedup_key>
` + "```" + `

**See surrounding context** around an issue (±5s window):

` + "```" + `
ascii logs myservice --around <dedup_key>
` + "```" + `

Dedup key format is ` + "`message`" + `` + pipe + `` + "`source_file`" + `.

**Compare runs** — see what changed between current and previous run:

` + "```" + `
ascii logs myservice --diff --component myservice/db
` + "```" + `

**Compare time windows** within the current run:

` + "```" + `
ascii logs myservice --diff-window 5m --component myservice/db
` + "```" + `

## Query profiling data

` + "```" + `
ascii profile myservice                          # all functions
ascii profile myservice --func handleRequest     # specific function
ascii profile myservice --sort max               # sort by max latency
ascii profile myservice --last 5m                # recent window
ascii profile myservice --diff                   # compare to previous run
` + "```" + `

## Diagnose a problem — workflow

1. ` + "`ascii status`" + ` — is the process running?
2. ` + "`ascii logs myservice --level error,warn --last 5m`" + ` — what's failing?
3. Pick a dedup_key from the output
4. ` + "`ascii logs myservice --inspect <key>`" + ` — how often, when did it start?
5. ` + "`ascii logs myservice --around <key>`" + ` — what else was happening?
6. ` + "`ascii logs myservice --diff --component X`" + ` — is this new since last run?
7. ` + "`ascii metrics`" + ` — is the ingestion pipeline healthy?

## Kill an orphaned process

If a prior daemon crash left a process running:

` + "```" + `
ascii kill-ghost myservice
` + "```" + `
`
