package installer

import (
	"errors"
	"testing"
)

func TestServiceOrderAndFailure(t *testing.T) {
	for fail := 0; fail <= 9; fail++ {
		count := 0
		failure := errors.New("stop")
		step := func(n int) func() error {
			return func() error {
				count++
				if count != n {
					t.Fatalf("step %d ran at %d", n, count)
				}
				if n == fail {
					return failure
				}
				return nil
			}
		}
		s := Services{Editor: step(1), Workers: step(2), Gateway: step(3), CheckGrafana: step(4), Prometheus: step(5), Logs: step(6), Notifications: step(7), Grafana: step(8), MonitoringReady: step(9)}
		err := s.Run()
		if fail == 0 {
			if count != 9 || err != nil {
				t.Fatal(count, err)
			}
		} else if count != fail || !errors.Is(err, failure) {
			t.Fatal(fail, count, err)
		}
	}
}

func TestComponentBarrier(t *testing.T) {
	trace := ""
	record := func(s string) func() error { return func() error { trace += s; return nil } }
	a := Component{Name: "a", Install: record("a"), Ready: record("A")}
	b := Component{Name: "b", Install: record("b"), Ready: record("B")}
	if runComponents([]Component{a, a}) == nil || trace != "" {
		t.Fatal("duplicate component caused side effects")
	}
	if err := runComponents([]Component{a, b}); err != nil || trace != "abAB" {
		t.Fatal(trace, err)
	}
}
