package skills

const overview = `# ASCII Skills

You manage processes, logs, and profiling through ASCII. Use these skills to operate the system.

## Available Skills

Run ` + "`ascii skills <name> [language]`" + ` to load a skill.

| Skill | Command | Use When |
|---|---|---|
| process-manager | ` + "`ascii skills process-manager`" + ` | Starting, stopping, configuring, or querying services |
| logger | ` + "`ascii skills logger [go/python/typescript]`" + ` | Adding structured logging to application code |
| profiler | ` + "`ascii skills profiler [go/python/typescript]`" + ` | Instrumenting functions for performance measurement |
| debugger | ` + "`ascii skills debugger`" + ` | Setting tracepoints on running Go processes |

## Commands At A Glance

` + "```" + `
ascii run <name> [profile]    Start a process
ascii stop <name>             Stop a process
ascii restart <name>          Restart a process
ascii status                  Get JSON status of all processes
ascii metrics                 Get JSON ingestion/store metrics
ascii logs <name> [flags]     Query logs (JSON output)
ascii profile <name> [flags]  Query profile data (JSON output)
ascii attach <name>           Open TUI for live viewing
ascii skills [name] [lang]    Load a skill
` + "```" + `

## Rules

1. All query commands return JSON — parse the output, do not scrape text
2. Processes are defined in ` + "`ascii.yaml`" + ` at the project root
3. Never query ` + "`~/.ascii/agent_store.duckdb`" + ` directly — always use ` + "`ascii logs`" + ` or ` + "`ascii profile`" + `
4. Load the specific skill before performing a task — each skill has the exact commands and flags you need
`
