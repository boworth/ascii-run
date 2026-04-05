package skills

const loggerPython = `# Skill: Python Logger

> Status: planned. The gRPC protocol is stable — use this skill when the Python client ships.

## Install

` + "```" + `
pip install ascii-log
` + "```" + `

## Create a logger

` + "```python" + `
from ascii_log import Logger

logger = Logger()               # auto-detect component from module name
logger = Logger("http")         # explicit component name
` + "```" + `

## Log with structured fields

` + "```python" + `
logger.info("order filled", symbol="AAPL", qty=100, price=187.50)
logger.warn("slow query", query=q, latency_ms=elapsed)
logger.error("connection failed", error=str(e))
logger.debug("cache lookup", key=key, hit=True)
` + "```" + `

## Render display blocks and dump data

` + "```python" + `
logger.ascii("╔══════════════╗\n║  STATUS: OK  ║\n╚══════════════╝")
logger.dump("state", {"orders": len(orders), "uptime": uptime})
` + "```" + `

## Shut down

` + "```python" + `
logger.close()  # or use as context manager
` + "```" + `

## Transport

Same gRPC unix socket as Go. Lazy connection, reconnect queue for standard entries.
The daemon sets ASCII_PROCESS_NAME automatically.
`
