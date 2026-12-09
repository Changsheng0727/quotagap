package tests

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

type report struct {
	Findings []struct {
		Kind, Object, File string
		Line               int
		Details            []string
	}
	Untrusted []string
}

func findings(t *testing.T, args ...string) []string {
	t.Helper()
	out, code := quotagap(t, append([]string{"-json"}, args...)...)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	var rep report
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range rep.Findings {
		got = append(got, f.Kind+" "+f.Object)
	}
	sort.Strings(got)
	return got
}

func TestExamples(t *testing.T) {
	cases := []struct {
		args []string
		want []string
	}{
		{[]string{"../examples/shop"}, []string{"HPA Deployment/api", "NOROOM CronJob/nightly-report", "REJECTED Deployment/search", "STUCK Deployment/worker"}},
		{[]string{"../examples/healthy"}, nil},
		{[]string{"../examples/podinfo"}, nil},
		{[]string{"../examples/atlantis"}, []string{"REJECTED Pod/atlantis-ui-test", "REJECTED StatefulSet/atlantis"}},
		{[]string{"-used", "running", "../examples/healthy/app.yaml", "../examples/live/shop-live.yaml"}, []string{"HPA Deployment/api", "STUCK Deployment/search", "STUCK Deployment/worker"}},
		{[]string{"-used", "ignore", "../examples/healthy/app.yaml", "../examples/live/shop-live.yaml"}, nil},
	}
	for _, c := range cases {
		got := findings(t, c.args...)
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%v:\n got  %v\n want %v", c.args, got, c.want)
		}
	}
}

func TestAtlantisIssue633Message(t *testing.T) {
	out, _ := quotagap(t, "../examples/atlantis")
	if !strings.Contains(out, "failed quota: compute: must specify limits.memory for: init-config") {
		t.Errorf("the message from runatlantis/helm-charts issue 633 is missing:\n%s", out)
	}
}

func TestFailFlag(t *testing.T) {
	for _, c := range []struct {
		dir  string
		want int
	}{{"../examples/shop", 1}, {"../examples/atlantis", 1}, {"../examples/healthy", 0}, {"../examples/podinfo", 0}} {
		if _, code := quotagap(t, c.dir); code != 0 {
			t.Errorf("%s without -fail: exit %d", c.dir, code)
		}
		if _, code := quotagap(t, "-fail", c.dir); code != c.want {
			t.Errorf("%s with -fail: exit %d, want %d", c.dir, code, c.want)
		}
	}
}

func TestLiveNeedsUsedFlag(t *testing.T) {
	_, code := quotagap(t, "../examples/healthy/app.yaml", "../examples/live/shop-live.yaml")
	if code != 2 {
		t.Errorf("status.used without -used: exit %d, want 2", code)
	}
}

// Each input of each example, replaced by something broken while the other
// input stays real, must give exit 3 and no result, with and without -fail.
func TestBrokenInput(t *testing.T) {
	examples := [][2]string{
		{"../examples/shop/app.yaml", "../examples/shop/policy.yaml"},
		{"../examples/healthy/app.yaml", "../examples/healthy/policy.yaml"},
		{"../examples/podinfo/podinfo.yaml", "../examples/podinfo/policy.yaml"},
		{"../examples/atlantis/atlantis.yaml", "../examples/atlantis/quota.yaml"},
	}
	dir := t.TempDir()
	garbage := make([]byte, 4096)
	for i := range garbage {
		garbage[i] = byte(i*7919 + i/13)
	}
	broken := func(real string) map[string]string {
		data, err := os.ReadFile(real)
		if err != nil {
			t.Fatal(err)
		}
		files := map[string][]byte{
			"empty":                      nil,
			"garbage":                    garbage,
			"first half":                 data[:len(data)/2],
			"cut in the last line":       data[:len(data)-3],
			"helm error":                 mustRead(t, "testdata/bad/helm-error.txt"),
			"helm --set error":           mustRead(t, "testdata/bad/helm-set-error.txt"),
			"kustomize missing resource": mustRead(t, "testdata/bad/kustomize-missing-resource.txt"),
			"kubectl unauthorized":       mustRead(t, "testdata/bad/kubectl-unauthorized.txt"),
			"kubectl unknown type":       mustRead(t, "testdata/bad/kubectl-typo.txt"),
			"kubectl empty list":         mustRead(t, "testdata/bad/kubectl-empty-list.yaml"),
			"the file twice":             append(append([]byte{}, data...), data...),
			"the other file instead":     nil, // filled in below
		}
		out := map[string]string{}
		for name, b := range files {
			p := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+"-"+filepath.Base(real))
			if err := os.WriteFile(p, b, 0o644); err != nil {
				t.Fatal(err)
			}
			out[name] = p
		}
		return out
	}
	for _, ex := range examples {
		for side := 0; side < 2; side++ {
			real, other := ex[side], ex[1-side]
			cases := broken(real)
			cases["the other file instead"] = other
			for name, p := range cases {
				for _, fail := range []bool{false, true} {
					args := []string{p, other}
					if fail {
						args = append([]string{"-fail"}, args...)
					}
					out, code := quotagap(t, args...)
					if code != 3 || !strings.Contains(out, "No result") {
						t.Errorf("%s replaced by %s (fail=%v): exit %d, want 3\n%s", real, name, fail, code, out)
					}
				}
			}
		}
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A policy cut right after "- type: Container" leaves a LimitRange item that
// sets nothing. It must not read as a namespace without defaults.
func TestPolicyCutAfterLimitType(t *testing.T) {
	data := mustRead(t, "../examples/shop/policy.yaml")
	lines := strings.SplitAfter(string(data), "\n")
	for _, n := range []int{9, 10} {
		p := filepath.Join(t.TempDir(), "policy.yaml")
		if err := os.WriteFile(p, []byte(strings.Join(lines[:n], "")), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"../examples/healthy/app.yaml", p}, {"-fail", "../examples/healthy/app.yaml", p}} {
			out, code := quotagap(t, args...)
			if code != 3 || !strings.Contains(out, "sets nothing") {
				t.Errorf("policy cut after line %d %v: exit %d, want 3\n%s", n, args, code, out)
			}
		}
	}
}
