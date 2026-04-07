package main

import (
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/bo/ascii/pkg/log"
	"testproject/cache"
	"testproject/db"
	"testproject/http"
	"testproject/scheduler"
	"testproject/worker"
)

var logger = log.NewLogger()

func main() {
	log.SetMemSampleRate(10)
	defer log.Close()

	logger.Info("testproject starting").
		Str("mode", mode()).
		Bool("stress", isStress()).
		Send()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	// stop is closed to broadcast shutdown to all goroutines.
	stop := make(chan struct{})

	var wg sync.WaitGroup
	wg.Add(5)
	go http.Run(&wg, stop)
	go db.Run(&wg, stop)
	go cache.Run(&wg, stop)
	go worker.Run(&wg, stop)
	go scheduler.Run(&wg, stop)

	if isStress() {
		wg.Add(1)
		go runStress(&wg, stop)
	}

	<-sigCh
	logger.Info("shutdown signal received").Send()
	close(stop)
	wg.Wait()
}

func mode() string {
	if isStress() {
		return "stress"
	}
	return "normal"
}

func isStress() bool {
	return os.Getenv("STRESS") == "1"
}
