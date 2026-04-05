package skills

const profilerPython = `# Skill: Python Profiler

> Status: planned. Use this skill when the Python client ships.

## Instrument a function

` + "```python" + `
from ascii_log import profile

@profile
def handle_order(order):
    ...

# or scope a specific block
with logger.profile("db_query"):
    result = db.execute(query)
` + "```" + `

## Enable memory profiling

` + "```python" + `
import ascii_log
ascii_log.set_mem_sample_rate(10)
` + "```" + `

## Query results

Same CLI as all languages — profile data is language-agnostic in DuckDB:

` + "```" + `
ascii profile myservice
ascii profile myservice --func handle_order
ascii profile myservice --diff
` + "```" + `
`
