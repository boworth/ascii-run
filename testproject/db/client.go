package db

import (
	"errors"
	"math/rand"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bo/ascii/pkg/log"
)

var logger = log.NewLogger()

var QueryCount atomic.Int64

var queries = []string{
	"SELECT * FROM orders WHERE status = ?",
	"INSERT INTO fills (order_id, qty, price) VALUES (?, ?, ?)",
	"UPDATE positions SET qty = qty + ? WHERE symbol = ?",
	"SELECT sum(pnl) FROM positions GROUP BY account",
	"DELETE FROM stale_quotes WHERE ts < ?",
}

func Run(wg *sync.WaitGroup, stop chan os.Signal) {
	defer wg.Done()
	for {
		delay := time.Duration(200+rand.Intn(800)) * time.Millisecond
		select {
		case <-stop:
			return
		case <-time.After(delay):
			query()
		}
	}
}

func query() {
	defer logger.Profile("query").Done()

	q := queries[rand.Intn(len(queries))]
	rows := rand.Intn(500)
	latency := time.Duration(2+rand.Intn(30)) * time.Millisecond
	QueryCount.Add(1)

	time.Sleep(latency)

	if rand.Float64() < 0.03 {
		logger.Error("query failed").
			Str("query", q).
			Dur("latency", latency).
			Err(errors.New("connection reset by peer")).
			Send()
		return
	}

	if latency > 20*time.Millisecond {
		logger.Warn("slow query").
			Str("query", q).
			Int("rows", rows).
			Dur("latency", latency).
			Send()
		return
	}

	logger.Debug("query").
		Str("query", q).
		Int("rows", rows).
		Dur("latency", latency).
		Send()
}
