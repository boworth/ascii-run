package skills

const loggerTypeScript = `# Skill: TypeScript Logger

> Status: planned. The gRPC protocol is stable — use this skill when the TypeScript client ships.

## Install

` + "```" + `
npm install @ascii/log
` + "```" + `

## Create a logger

` + "```typescript" + `
import { Logger } from "@ascii/log";

const logger = new Logger();          // auto-detect component from module
const logger = new Logger("http");    // explicit component name
` + "```" + `

## Log with structured fields

` + "```typescript" + `
logger.info("order filled", { symbol: "AAPL", qty: 100, price: 187.50 });
logger.warn("slow query", { query: q, latency_ms: elapsed });
logger.error("connection failed", { error: e.message });
logger.debug("cache lookup", { key, hit: true });
` + "```" + `

## Render display blocks and dump data

` + "```typescript" + `
logger.ascii("╔══════════════╗\n║  STATUS: OK  ║\n╚══════════════╝");
logger.dump("state", { orders: orders.length, uptime });
` + "```" + `

## Shut down

` + "```typescript" + `
logger.close();  // or use ` + "`using`" + ` for auto-dispose
` + "```" + `

## Transport

Same gRPC unix socket as Go. Lazy connection, reconnect queue for standard entries.
The daemon sets ASCII_PROCESS_NAME automatically.
`
