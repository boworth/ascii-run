package cache

import (
	"math/rand"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bo/ascii/pkg/log"
)

var logger = log.NewLogger()

var (
	HitCount  atomic.Int64
	MissCount atomic.Int64
)

var keys = []string{"user:1001", "user:1002", "order:5001", "position:AAPL", "risk:portfolio", "quote:TSLA"}

func Run(wg *sync.WaitGroup, stop chan os.Signal) {
	defer wg.Done()
	for {
		delay := time.Duration(50+rand.Intn(200)) * time.Millisecond
		select {
		case <-stop:
			return
		case <-time.After(delay):
			lookup(keys[rand.Intn(len(keys))])
		}
	}
}

func lookup(key string) {
	defer logger.Profile("lookup").Done()

	if rand.Float64() < 0.7 {
		HitCount.Add(1)
		logger.Debug("cache hit").Str("key", key).Send()
	} else {
		MissCount.Add(1)
		logger.Info("cache miss").Str("key", key).Send()
	}

	if rand.Float64() < 0.05 {
		logger.Warn("eviction").Str("key", key).Str("reason", "ttl_expired").Send()
	}
}
