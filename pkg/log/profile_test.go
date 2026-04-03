package log

import (
	"testing"
)

func BenchmarkProfileTimeOnly(b *testing.B) {
	SetMemSampleRate(0)
	l := &Logger{component: "bench"}
	// warm up the profiler
	h := l.Profile("TestFunc")
	h.Done()
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		h := l.Profile("TestFunc")
		h.Done()
	}
}

func BenchmarkProfileMemEveryCall(b *testing.B) {
	SetMemSampleRate(1)
	defer SetMemSampleRate(0)
	l := &Logger{component: "bench"}
	h := l.Profile("TestFunc")
	h.Done()
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		h := l.Profile("TestFunc")
		h.Done()
	}
}

func BenchmarkProfileMemEvery100(b *testing.B) {
	SetMemSampleRate(100)
	defer SetMemSampleRate(0)
	l := &Logger{component: "bench"}
	h := l.Profile("TestFunc")
	h.Done()
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		h := l.Profile("TestFunc")
		h.Done()
	}
}
