package scheduler

import (
	"fmt"
	"math/rand"
	"os"
	"sync"
	"time"

	"github.com/bo/ascii/pkg/log"
)

var logger = log.NewLogger()

var tasks = []string{"daily_recon", "hourly_snapshot", "risk_sweep", "stale_cleanup", "report_push"}

func Run(wg *sync.WaitGroup, stop chan os.Signal) {
	defer wg.Done()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	var cycle int
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			cycle++
			run(tasks[cycle%len(tasks)], cycle)
		}
	}
}

func run(task string, cycle int) {
	defer logger.Profile("run").Done()

	logger.Info("scheduled task starting").Str("task", task).Int("cycle", cycle).Send()

	latency := time.Duration(50+rand.Intn(200)) * time.Millisecond
	time.Sleep(latency)

	if rand.Float64() < 0.08 {
		logger.Error("scheduled task failed").
			Str("task", task).
			Int("cycle", cycle).
			Dur("latency", latency).
			Err(fmt.Errorf("timeout in %s", task)).
			Send()
		return
	}

	logger.Info("scheduled task completed").
		Str("task", task).
		Int("cycle", cycle).
		Dur("latency", latency).
		Send()

	// Dump full state periodically — exercises the Dump API
	if cycle%5 == 0 {
		logger.Dump("scheduler state", map[string]any{
			"cycle":      cycle,
			"next_tasks": tasks,
			"last_run":   time.Now().Format(time.RFC3339),
		})
	}
}
