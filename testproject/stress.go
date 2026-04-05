package main

import (
	"math/rand"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bo/ascii/pkg/log"
)

func runStress(wg *sync.WaitGroup, stop chan os.Signal) {
	defer wg.Done()

	sl := log.NewLogger("stress")
	sl.Info("stress generator starting").Int("target_rate_hz", 1000).Send()

	var count atomic.Int64
	ticker := time.NewTicker(1 * time.Millisecond)
	defer ticker.Stop()

	report := time.NewTicker(5 * time.Second)
	defer report.Stop()

	for {
		select {
		case <-stop:
			sl.Info("stress generator stopping").Int64("total_sent", count.Load()).Send()
			return
		case <-ticker.C:
			n := count.Add(1)
			sl.Info("stress event").
				Int64("seq", n).
				Float("value", rand.Float64()*1000).
				Bool("synthetic", true).
				Any("tags", []string{"load", "test", "perf"}).
				Send()
		case <-report.C:
			sl.Warn("stress checkpoint").Int64("total", count.Load()).Send()
		}
	}
}
