package main

import (
	"fmt"
	"time"
)

func main() {
	fmt.Println("test service starting")
	for i := 0; ; i++ {
		fmt.Printf("[%d] tick %s\n", i, time.Now().Format("15:04:05"))
		time.Sleep(1 * time.Second)
	}
}
