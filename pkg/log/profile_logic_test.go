package log

import "testing"

func TestProfilerRecordMinWithPreinitializedStats(t *testing.T) {
	p := &profilerState{funcs: map[string]*profileStats{"f": {}}}

	p.record("f", 123, false, 0, 0)

	s := p.funcs["f"]
	if s == nil {
		t.Fatal("missing stats for function")
	}
	if s.minNs != 123 {
		t.Fatalf("expected min_ns=123, got %d", s.minNs)
	}
	if s.maxNs != 123 {
		t.Fatalf("expected max_ns=123, got %d", s.maxNs)
	}
}
