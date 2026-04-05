package skills

const profilerGo = `# Skill: Go Profiler

Use this skill to instrument Go functions for performance measurement under ASCII.

## Instrument a function

One line — add a defer at the top of any function you want to measure:

` + "```go" + `
func HandleOrder(order Order) error {
    defer logger.Profile("HandleOrder").Done()
    // ... function body ...
}
` + "```" + `

This captures wall time automatically. Results are aggregated locally and flushed to the daemon every 5 seconds.

## Enable memory profiling

Off by default (zero overhead). Turn it on with a sample rate:

` + "```go" + `
log.SetMemSampleRate(10)   // sample heap stats every 10th call per function
log.SetMemSampleRate(1)    // every call (~17us overhead from ReadMemStats)
log.SetMemSampleRate(0)    // disabled (default)
` + "```" + `

## Query profile data

See all profiled functions:

` + "```" + `
ascii profile myservice
` + "```" + `

Filter and sort:

` + "```" + `
ascii profile myservice --func HandleOrder     # specific function
ascii profile myservice --sort max             # sort by worst-case latency
ascii profile myservice --sort avg             # sort by average (default)
ascii profile myservice --sort total           # sort by total time spent
ascii profile myservice --sort count           # sort by call count
ascii profile myservice --last 5m              # last 5 minutes only
ascii profile myservice --limit 10             # top 10
` + "```" + `

## Compare across runs

Did performance change after a restart?

` + "```" + `
ascii profile myservice --diff
` + "```" + `

Compare to a specific previous run:

` + "```" + `
ascii profile myservice --diff --diff-run myservice-1712345678
` + "```" + `

Output includes per-function deltas: count change, avg_ns change, max_ns change.

## What the output looks like

` + "```json" + `
{
  "process": "myservice",
  "run_id": "myservice-1712345678",
  "functions": [
    {
      "function": "HandleOrder",
      "count": 1520,
      "avg_ns": 4250000,
      "min_ns": 980000,
      "max_ns": 28000000,
      "total_ns": 6460000000,
      "avg_alloc_bytes": 2048,
      "avg_allocs": 12
    }
  ]
}
` + "```" + `

## Performance cost

- Hot path: ~20-50ns per call (two clock reads + map write under lock)
- ProfileHandle is pooled (sync.Pool) — no allocations
- Memory sampling uses ReadMemStats which has a brief STW — control frequency with the sample rate
- Only aggregated summaries cross the wire, not per-call data
`
