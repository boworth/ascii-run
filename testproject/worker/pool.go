package worker

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bo/ascii/pkg/log"
)

var logger = log.NewLogger()

var JobsDone atomic.Int64

var taskTypes = []string{"reconcile", "risk_calc", "pnl_update", "margin_check", "report_gen"}

type job struct {
	id       int64
	taskType string
	payload  float64
}

func Run(wg *sync.WaitGroup, stop chan os.Signal) {
	defer wg.Done()

	jobs := make(chan job, 20)

	var poolWg sync.WaitGroup
	for i := 0; i < 3; i++ {
		poolWg.Add(1)
		go func(id int) {
			defer poolWg.Done()
			for j := range jobs {
				process(id, j)
			}
		}(i)
	}

	var jobID int64
	for {
		delay := time.Duration(300+rand.Intn(700)) * time.Millisecond
		select {
		case <-stop:
			close(jobs)
			poolWg.Wait()
			return
		case <-time.After(delay):
			jobID++
			j := job{
				id:       jobID,
				taskType: taskTypes[rand.Intn(len(taskTypes))],
				payload:  math.Round(rand.Float64()*10000) / 100,
			}
			select {
			case jobs <- j:
			default:
				logger.Warn("job queue full, dropping").
					Int64("job_id", j.id).
					Str("type", j.taskType).
					Send()
			}
		}
	}
}

func process(workerID int, j job) {
	defer logger.Profile("process").Done()

	latency := time.Duration(10+rand.Intn(100)) * time.Millisecond
	time.Sleep(latency)
	JobsDone.Add(1)

	if rand.Float64() < 0.05 {
		logger.Error("job failed").
			Int64("job_id", j.id).
			Str("type", j.taskType).
			Float("payload", j.payload).
			Int("worker", workerID).
			Dur("latency", latency).
			Err(fmt.Errorf("processing error in %s", j.taskType)).
			Send()
		return
	}

	logger.Info("job done").
		Int64("job_id", j.id).
		Str("type", j.taskType).
		Float("payload", j.payload).
		Int("worker", workerID).
		Dur("latency", latency).
		Send()
}
