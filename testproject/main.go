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

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)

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

	<-stop
	logger.Info("shutdown signal received").Send()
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
