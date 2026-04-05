package skills

const profilerTypeScript = `# Skill: TypeScript Profiler

> Status: planned. Use this skill when the TypeScript client ships.

## Instrument a function

` + "```typescript" + `
const done = logger.profile("handleOrder");
await processOrder(order);
done();

// auto-dispose with TC39 Explicit Resource Management
using _ = logger.profile("handleOrder");
await processOrder(order);
` + "```" + `

## Enable memory profiling

` + "```typescript" + `
import { setMemSampleRate } from "@ascii/log";
setMemSampleRate(10);
` + "```" + `

## Query results

Same CLI as all languages — profile data is language-agnostic in DuckDB:

` + "```" + `
ascii profile myservice
ascii profile myservice --func handleOrder
ascii profile myservice --diff
` + "```" + `
`
