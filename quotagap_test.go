package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseQuantity(t *testing.T) {
	cases := []struct{ in, want string }{
		{"500m", "500m"}, {"0.5", "500m"}, {"1", "1"}, {"1.5", "1500m"},
		{"2Gi", "2Gi"}, {"1536Mi", "1536Mi"}, {"1024Mi", "1Gi"}, {"1000M", "1G"},
		{"129e6", "129M"}, {"1e3", "1k"}, {"100k", "100k"}, {"0.1m", "100u"},
		{"+3", "3"}, {"1Ki", "1Ki"}, {"0", "0"}, {".5", "500m"},
	}
	for _, c := range cases {
		q, err := ParseQuantity(c.in)
		if err != nil {
			t.Errorf("%s: %v", c.in, err)
			continue
		}
		if q.String() != c.want {
			t.Errorf("%s: got %s, want %s", c.in, q, c.want)
		}
	}
	for _, bad := range []string{"", "abc", "1.2.3", "Gi", "1Gb", "1 Gi", "1e", "--1", "1e99", "."} {
		if _, err := ParseQuantity(bad); err == nil {
			t.Errorf("%q: expected an error", bad)
		}
	}
	if Q("1Gi").Cmp(Q("1024Mi")) != 0 || Q("1G").Cmp(Q("1Gi")) >= 0 || Q("500m").Cmp(Q("0.5")) != 0 {
		t.Error("comparisons are wrong")
	}
	if n := Q("2260Mi").Div(Q("512Mi")); n != 4 {
		t.Errorf("Div: got %d", n)
	}
}

func TestLimitRangeDefaulting(t *testing.T) {
	it := defaultLimitRangeItem(LimitRangeItem{Type: "Container", Max: ResourceList{"cpu": Q("2")}, Min: ResourceList{"memory": Q("64Mi")}})
	if it.Default["cpu"].String() != "2" || it.DefaultRequest["cpu"].String() != "2" {
		t.Errorf("max should become the default limit and request: %v %v", it.Default, it.DefaultRequest)
	}
	if it.DefaultRequest["memory"].String() != "64Mi" {
		t.Errorf("min should become the default request: %v", it.DefaultRequest)
	}
	if _, ok := it.Default["memory"]; ok {
		t.Error("min must not set a default limit")
	}
}

func TestPodTotalsWithSidecars(t *testing.T) {
	// The numbers of oracle case 09-sidecars: setup 600m, then the proxy
	// sidecar 100m, then wait 400m next to it, then app 200m with the proxy.
	cs := []EvalContainer{
		{Name: "setup", Init: true, Req: ResourceList{"cpu": Q("600m")}},
		{Name: "proxy", Init: true, Sidecar: true, Req: ResourceList{"cpu": Q("100m")}},
		{Name: "wait", Init: true, Req: ResourceList{"cpu": Q("400m")}},
		{Name: "app", Req: ResourceList{"cpu": Q("200m")}},
	}
	req, _ := podTotals(cs)
	if req["cpu"].String() != "600m" {
		t.Errorf("got %s, want 600m", req["cpu"])
	}
	cs[0].Req["cpu"] = Q("100m")
	req, _ = podTotals(cs)
	if req["cpu"].String() != "500m" { // wait 400m + proxy 100m
		t.Errorf("got %s, want 500m", req["cpu"])
	}
}

func TestScaled(t *testing.T) {
	var v IntOrString
	if v.scaled(1, "25%", true) != 1 || v.scaled(1, "25%", false) != 0 || v.scaled(10, "25%", true) != 3 || v.scaled(10, "25%", false) != 2 {
		t.Error("25% defaults are wrong")
	}
}

func objectsFrom(t *testing.T, docs string) []*Object {
	t.Helper()
	in := &Input{}
	in.loadFile("test.yaml", []byte(docs))
	if len(in.Untrusted) > 0 {
		t.Fatalf("untrusted: %v", in.Untrusted)
	}
	return in.Objects
}

const quota = `apiVersion: v1
kind: ResourceQuota
metadata: {name: q}
spec:
  hard: {requests.cpu: "1", limits.memory: 1Gi}
`

func deploy(name, replicas, resources string) string {
	return `---
apiVersion: apps/v1
kind: Deployment
metadata: {name: ` + name + `}
spec:
  replicas: ` + replicas + `
  selector: {matchLabels: {app: x}}
  template:
    metadata: {labels: {app: x}}
    spec:
      containers:
      - name: c
        image: x
        resources: ` + resources + `
`
}

func kinds(r *Result) []string {
	var out []string
	for _, ns := range r.Namespaces {
		for _, f := range ns.Findings {
			out = append(out, f.Kind+" "+f.Object)
		}
	}
	return out
}

func TestCheckKinds(t *testing.T) {
	cases := []struct {
		name, docs string
		want       []string
	}{
		{"fits", quota + deploy("a", "2", "{requests: {cpu: 200m}, limits: {memory: 256Mi}}"), nil},
		{"must specify", quota + deploy("a", "1", "{requests: {cpu: 200m}}"), []string{"REJECTED Deployment/a"}},
		{"over", quota + deploy("a", "3", "{requests: {cpu: 400m}, limits: {memory: 256Mi}}"), []string{"OVERQUOTA ResourceQuota/q"}},
		{"stuck", quota + deploy("a", "1", "{requests: {cpu: 600m}, limits: {memory: 256Mi}}"), []string{"STUCK Deployment/a"}},
		{"stuck but can drop a pod", quota + deploy("a", "4", "{requests: {cpu: 250m}, limits: {memory: 256Mi}}"), nil},
	}
	for _, c := range cases {
		r := check(objectsFrom(t, c.docs), Options{})
		if len(r.Untrusted) > 0 {
			t.Errorf("%s: untrusted %v", c.name, r.Untrusted)
			continue
		}
		if got := kinds(r); strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestStuckNeedsMaxUnavailableZero(t *testing.T) {
	r := check(objectsFrom(t, quota+deploy("a", "4", "{requests: {cpu: 250m}, limits: {memory: 256Mi}}")), Options{})
	notes := strings.Join(r.Namespaces[0].Notes, "\n")
	if !strings.Contains(notes, "removes up to 1 old pods") {
		t.Errorf("expected a note about rollouts without surge room, got %q", notes)
	}
}

func TestUsedModes(t *testing.T) {
	live := `apiVersion: v1
kind: ResourceQuota
metadata: {name: q}
spec:
  hard: {requests.cpu: "1"}
status:
  hard: {requests.cpu: "1"}
  used: {requests.cpu: 700m}
`
	docs := live + deploy("a", "1", "{requests: {cpu: 200m}}")
	r := check(objectsFrom(t, docs), Options{})
	if !r.HasUsed {
		t.Fatal("status.used not seen")
	}
	if got := kinds(check(objectsFrom(t, docs), Options{Used: "ignore"})); len(got) != 0 {
		t.Errorf("ignore: %v", got)
	}
	// running: 700m used, a surge pod of 200m fits.
	if got := kinds(check(objectsFrom(t, docs), Options{Used: "running"})); len(got) != 0 {
		t.Errorf("running: %v", got)
	}
	// new: 700m + 200m = 900m, and the surge pod doesn't fit.
	if got := kinds(check(objectsFrom(t, docs), Options{Used: "new"})); strings.Join(got, ",") != "STUCK Deployment/a" {
		t.Errorf("new: %v", got)
	}
}

func TestUntrusted(t *testing.T) {
	good := quota + deploy("a", "1", "{requests: {cpu: 200m}, limits: {memory: 256Mi}}")
	cases := []struct{ name, docs, want string }{
		{"no policy", deploy("a", "1", "{}"), "no ResourceQuota or LimitRange"},
		{"no workloads", quota, "no workloads"},
		{"only a service", quota + "---\napiVersion: v1\nkind: Service\nmetadata: {name: s}\nspec:\n  ports: [{port: 80}]\n", "no workloads"},
		{"duplicate", good + deploy("a", "1", "{}"), "appears twice"},
		{"custom resource with pods", good + "---\napiVersion: argoproj.io/v1alpha1\nkind: Rollout\nmetadata: {name: r}\nspec:\n  template:\n    spec:\n      containers: [{name: c, image: x}]\n", "can't count custom resources"},
		{"daemonset without nodes", good + "---\napiVersion: apps/v1\nkind: DaemonSet\nmetadata: {name: d}\nspec:\n  template:\n    spec:\n      containers: [{name: c, image: x}]\n", "-nodes"},
		{"pod-level resources", good + "---\napiVersion: v1\nkind: Pod\nmetadata: {name: p}\nspec:\n  resources: {limits: {memory: 1Gi}}\n  containers: [{name: c, image: x}]\n", "pod-level resources"},
		{"scope", strings.Replace(good, "spec:\n  hard:", "spec:\n  scopes: [CrossNamespacePodAffinity]\n  hard:", 1), "CrossNamespacePodAffinity"},
		{"bad quantity", strings.Replace(good, `"1"`, `"one"`, 1), "not a valid quantity"},
		{"no image", quota + "---\napiVersion: v1\nkind: Pod\nmetadata: {name: p}\nspec:\n  containers: [{name: c}]\n", "without a name or an image"},
		{"no spec.hard", "apiVersion: v1\nkind: ResourceQuota\nmetadata: {name: q}\nspec: {}\n" + deploy("a", "1", "{}"), "no spec.hard"},
		{"two items of one type", "apiVersion: v1\nkind: LimitRange\nmetadata: {name: l}\nspec:\n  limits:\n  - type: Container\n    max: {cpu: 1}\n  - type: Container\n    max: {cpu: 2}\n" + deploy("a", "1", "{}"), "two items of type Container"},
		{"no template", quota + "---\napiVersion: apps/v1\nkind: Deployment\nmetadata: {name: d}\nspec:\n  replicas: 1\n", "no pod template"},
		{"hpa cut", good + "---\napiVersion: autoscaling/v2\nkind: HorizontalPodAutoscaler\nmetadata: {name: h}\nspec:\n  minReplicas: 1\n", "maxReplicas"},
		{"workloads elsewhere", "apiVersion: v1\nkind: ResourceQuota\nmetadata: {name: q, namespace: a}\nspec:\n  hard: {pods: \"1\"}\n---\napiVersion: v1\nkind: ResourceQuota\nmetadata: {name: q, namespace: b}\nspec:\n  hard: {pods: \"1\"}\n" + deploy("a", "1", "{}"), "the workloads are in namespace default"},
	}
	for _, c := range cases {
		in := &Input{}
		in.loadFile("test.yaml", []byte(c.docs))
		var reasons []string
		reasons = append(reasons, in.Untrusted...)
		if len(in.Untrusted) == 0 {
			reasons = append(reasons, check(in.Objects, Options{}).Untrusted...)
		}
		if !strings.Contains(strings.Join(reasons, "\n"), c.want) {
			t.Errorf("%s: want a reason containing %q, got %q", c.name, c.want, reasons)
		}
	}
}

func TestLoadRefuses(t *testing.T) {
	cases := map[string]string{
		"":                             "empty",
		"   \n\n":                      "empty",
		"\x00\x01\x02":                 "not a text file",
		"Error: path not found\n":      "no apiVersion or kind",
		"kind: [\n":                    "not valid YAML",
		"apiVersion: v1\nkind: Pod":    "newline",
		"- a\n- b\n":                   "not a Kubernetes object",
		"just text\n":                  "not a Kubernetes object",
		"apiVersion: v1\nkind: Pod\n":  "no metadata.name",
		"items:\n- a: b\nkind: List\n": "no apiVersion",
	}
	for docs, want := range cases {
		in := &Input{}
		in.loadFile("x.yaml", []byte(docs))
		if !strings.Contains(strings.Join(in.Untrusted, "\n"), want) {
			t.Errorf("%q: want %q, got %v", docs, want, in.Untrusted)
		}
	}
}

func TestRunExitCodes(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	bad := write("bad.yaml", quota+deploy("a", "1", "{requests: {cpu: 200m}}"))
	good := write("good.yaml", quota+deploy("a", "1", "{requests: {cpu: 200m}, limits: {memory: 256Mi}}"))
	empty := write("empty.yaml", "")
	var out, errb bytes.Buffer
	for _, c := range []struct {
		args []string
		want int
	}{
		{[]string{bad}, 0}, {[]string{"-fail", bad}, 1}, {[]string{"-fail", good}, 0},
		{[]string{empty}, 3}, {[]string{"-fail", empty}, 3}, {[]string{"-fail", good, empty}, 3},
		{[]string{}, 2}, {[]string{"-used", "maybe", good}, 2}, {[]string{"-nodes", "-1", good}, 2},
		{[]string{"-bogus", good}, 2}, {[]string{filepath.Join(dir, "missing.yaml")}, 3},
		{[]string{t.TempDir()}, 3},
	} {
		out.Reset()
		errb.Reset()
		if got := run(c.args, strings.NewReader(""), &out, &errb); got != c.want {
			t.Errorf("%v: exit %d, want %d\n%s%s", c.args, got, c.want, out.String(), errb.String())
		}
	}
	// stdin works and is checked like a file.
	out.Reset()
	if got := run([]string{"-fail", "-"}, strings.NewReader(quota+deploy("a", "1", "{requests: {cpu: 200m}}")), &out, &errb); got != 1 {
		t.Errorf("stdin: exit %d\n%s", got, out.String())
	}
	out.Reset()
	if got := run([]string{"-fail", "-"}, strings.NewReader("Error: INSTALLATION FAILED: x\n"), &out, &errb); got != 3 {
		t.Errorf("stdin with a helm error: exit %d\n%s", got, out.String())
	}
	// JSON output when the input can't be trusted.
	out.Reset()
	if got := run([]string{"-json", empty}, strings.NewReader(""), &out, &errb); got != 3 {
		t.Errorf("json untrusted: exit %d", got)
	}
	var rep jsonReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil || len(rep.Untrusted) == 0 || len(rep.Findings) != 0 {
		t.Errorf("json untrusted report: %v %s", err, out.String())
	}
}

func TestUncheckedNamespaceIsListed(t *testing.T) {
	docs := "apiVersion: v1\nkind: ResourceQuota\nmetadata: {name: q, namespace: a}\nspec:\n  hard: {pods: \"5\"}\n" +
		strings.Replace(deploy("x", "1", "{}"), "metadata: {name: x}", "metadata: {name: x, namespace: a}", 1) +
		strings.Replace(deploy("y", "1", "{}"), "metadata: {name: y}", "metadata: {name: y, namespace: b}", 1)
	r := check(objectsFrom(t, docs), Options{})
	if len(r.Untrusted) > 0 || len(r.Unchecked) != 1 || !strings.Contains(r.Unchecked[0], "namespace b") {
		t.Errorf("got untrusted %v, unchecked %v", r.Untrusted, r.Unchecked)
	}
	var out bytes.Buffer
	writeText(&out, r, Options{})
	if !strings.Contains(out.String(), "Not checked: namespace b has 1 workload") {
		t.Errorf("text output doesn't list it:\n%s", out.String())
	}
}
