package http

import (
	"fmt"
	"math/rand"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bo/ascii/pkg/log"
)

var logger = log.NewLogger()

var ReqCount atomic.Int64

var (
	paths   = []string{"/api/orders", "/api/users", "/api/health", "/api/positions", "/api/fills", "/api/risk"}
	methods = []string{"GET", "GET", "GET", "POST", "GET", "GET"}
)

func Run(wg *sync.WaitGroup, stop chan os.Signal) {
	defer wg.Done()
	for {
		delay := time.Duration(100+rand.Intn(400)) * time.Millisecond
		select {
		case <-stop:
			return
		case <-time.After(delay):
			handleRequest()
		}
	}
}

func handleRequest() {
	defer logger.Profile("handleRequest").Done()

	idx := rand.Intn(len(paths))
	path := paths[idx]
	method := methods[idx]
	status := pickStatus()
	latency := time.Duration(1+rand.Intn(50)) * time.Millisecond

	time.Sleep(latency)
	ReqCount.Add(1)

	switch {
	case status >= 500:
		logger.Error("request failed").
			Str("method", method).
			Str("path", path).
			Int("status", status).
			Dur("latency", latency).
			Err(fmt.Errorf("internal server error on %s", path)).
			Send()
	case status >= 400:
		logger.Warn("client error").
			Str("method", method).
			Str("path", path).
			Int("status", status).
			Dur("latency", latency).
			Send()
	default:
		logger.Info("request").
			Str("method", method).
			Str("path", path).
			Int("status", status).
			Dur("latency", latency).
			Send()
	}
}

func pickStatus() int {
	r := rand.Float64()
	switch {
	case r < 0.85:
		return 200
	case r < 0.92:
		return 201
	case r < 0.96:
		return 400
	case r < 0.98:
		return 404
	default:
		return 500
	}
}
