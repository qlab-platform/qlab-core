package observability

import "testing"

func TestSelfSeries(t *testing.T) {
	raw := "qlab_cpu_cores{tenant=\"self\",app=\"a\"} 1\n"
	if formatNamespace("tenant-self", raw) != raw {
		t.Fatal("tenant self affected")
	}
	if got := formatNamespace(selfNS, raw); got != "qlab_self_cpu_cores{namespace=\"qlab-self\",app=\"a\"} 1\n" {
		t.Fatal(got)
	}
}
