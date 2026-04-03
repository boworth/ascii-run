package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/bo/ascii/pkg/log"
)

var logger = log.NewLogger()

func main() {
	logger.Info("test service starting").Send()

	for i := 0; ; i++ {
		logger.Info("tick").Int("count", i).Str("time", time.Now().Format("15:04:05")).Send()

		if i%5 == 0 && i > 0 {
			logger.Warn("periodic check").Int("iteration", i).Send()
		}

		if i%10 == 0 && i > 0 {
			// demo ASCII display block
			var buf strings.Builder
			buf.WriteString(strings.Repeat("=", 40) + "\n")
			buf.WriteString("  STATUS REPORT\n")
			buf.WriteString(strings.Repeat("=", 40) + "\n")
			buf.WriteString(fmt.Sprintf("  Ticks:   %d\n", i))
			buf.WriteString(fmt.Sprintf("  Uptime:  %s\n", time.Duration(i)*time.Second))
			buf.WriteString(fmt.Sprintf("  Status:  healthy\n"))
			buf.WriteString(strings.Repeat("=", 40))
			logger.ASCII(buf.String())
		}

		if i%7 == 0 && i > 0 {
			// demo Dump — backend only
			logger.Dump("state snapshot", map[string]any{
				"tick":   i,
				"uptime": time.Duration(i) * time.Second,
				"status": "ok",
			})
		}

		time.Sleep(1 * time.Second)
	}
}
