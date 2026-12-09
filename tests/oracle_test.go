package tests

// TestOracle checks quotagap's predictions against a real kube-apiserver with
// the LimitRanger and ResourceQuota admission plugins. For each case in
// testdata/oracle it creates the namespace's LimitRanges, ResourceQuotas and
// objects, then creates every pod the workloads would create at steady state,
// then the extra pods of each rollout, autoscaler maximum and Job, and
// compares what the API server accepts and the errors it returns with what
// quotagap reported. There is no controller-manager, so the test fills in
// quota status itself and resets status.used after each extra batch.
//
// It needs QUOTAGAP_KUBECTL, a command that runs kubectl against that API
// server. scripts/oracle.sh starts etcd and kube-apiserver from the envtest
// binaries and sets it.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type oracleWorkload struct {
	Object         string   `json:"object"`
	Pods           int      `json:"pods"`
	Surge          int      `json:"surge"`
	MaxUnavailable int      `json:"maxUnavailable"`
	HPAMax         int      `json:"hpaMaxReplicas"`
	Transient      string   `json:"transient"`
	SurgeRoom      int      `json:"surgeRoom"`
	ScaleRoom      int      `json:"scaleRoom"`
	Room           int      `json:"room"`
	Rejected       []string `json:"rejected"`
}

type oracleReport struct {
	Findings []struct {
		Kind    string   `json:"kind"`
		Object  string   `json:"object"`
		Details []string `json:"details"`
	} `json:"findings"`
	Namespaces []struct {
		Workloads []oracleWorkload `json:"workloads"`
	} `json:"namespaces"`
	Untrusted []string `json:"untrusted"`
}

type kube struct {
	t   *testing.T
	cmd string
	ns  string
}

func (k kube) run(stdin []byte, args ...string) (string, error) {
	cmd := exec.Command(k.cmd, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (k kube) create(obj map[string]any) (string, error) {
	data, err := json.Marshal(obj)
	if err != nil {
		k.t.Fatal(err)
	}
	return k.run(data, "-n", k.ns, "create", "-f", "-")
}

func (k kube) quotaStatus() map[string]map[string]any {
	out, err := k.run(nil, "-n", k.ns, "get", "resourcequota", "-o", "json")
	if err != nil {
		k.t.Fatalf("%v: %s", err, out)
	}
	var list struct {
		Items []struct {
			Metadata struct{ Name string }
			Spec     struct{ Hard map[string]any }
			Status   struct{ Used map[string]any }
		}
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		k.t.Fatal(err)
	}
	st := map[string]map[string]any{}
	for _, it := range list.Items {
		st[it.Metadata.Name] = it.Status.Used
	}
	return st
}

// setUsed writes status.hard from spec.hard and status.used, as the quota
// controller would.
func (k kube) setUsed(used map[string]map[string]any) {
	out, err := k.run(nil, "-n", k.ns, "get", "resourcequota", "-o", "json")
	if err != nil {
		k.t.Fatalf("%v: %s", err, out)
	}
	var list struct {
		Items []struct {
			Metadata struct{ Name string }
			Spec     struct{ Hard map[string]any }
		}
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		k.t.Fatal(err)
	}
	for _, it := range list.Items {
		u := used[it.Metadata.Name]
		if u == nil {
			u = map[string]any{}
			for r := range it.Spec.Hard {
				u[r] = "0"
			}
		}
		patch, _ := json.Marshal(map[string]any{"status": map[string]any{"hard": it.Spec.Hard, "used": u}})
		if out, err := k.run(nil, "-n", k.ns, "patch", "resourcequota", it.Metadata.Name, "--subresource=status", "--type=merge", "-p", string(patch)); err != nil {
			k.t.Fatalf("%v: %s", err, out)
		}
	}
}

func readObjects(t *testing.T, dir string) []map[string]any {
	files, _ := filepath.Glob(filepath.Join(dir, "*.yaml"))
	sort.Strings(files)
	var objs []map[string]any
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		dec := yaml.NewDecoder(bytes.NewReader(data))
		for {
			var m map[string]any
			if err := dec.Decode(&m); err != nil {
				break
			}
			if m != nil {
				objs = append(objs, m)
			}
		}
	}
	return objs
}

func get(m any, path ...string) any {
	for _, p := range path {
		mm, ok := m.(map[string]any)
		if !ok {
			return nil
		}
		m = mm[p]
	}
	return m
}

func str(m any, path ...string) string {
	s, _ := get(m, path...).(string)
	return s
}

func isHook(o map[string]any) bool {
	return str(o, "metadata", "annotations", "helm.sh/hook") != ""
}

// podTemplate returns the pod template of a workload object.
func podTemplate(o map[string]any) map[string]any {
	switch str(o, "kind") {
	case "Pod":
		return map[string]any{"metadata": get(o, "metadata"), "spec": get(o, "spec")}
	case "CronJob":
		t, _ := get(o, "spec", "jobTemplate", "spec", "template").(map[string]any)
		return t
	}
	t, _ := get(o, "spec", "template").(map[string]any)
	return t
}

func podFrom(o map[string]any, name string) map[string]any {
	tpl := podTemplate(o)
	meta := map[string]any{"name": name}
	if l := get(tpl, "metadata", "labels"); l != nil {
		meta["labels"] = l
	}
	return map[string]any{"apiVersion": "v1", "kind": "Pod", "metadata": meta, "spec": get(tpl, "spec")}
}

func TestOracle(t *testing.T) {
	kc := os.Getenv("QUOTAGAP_KUBECTL")
	if kc == "" {
		t.Skip("QUOTAGAP_KUBECTL is not set; run scripts/oracle.sh to test against a real kube-apiserver")
	}
	dirs, _ := filepath.Glob("testdata/oracle/*")
	dirs = append(dirs, "../examples/shop", "../examples/healthy", "../examples/atlantis", "../examples/podinfo")
	if len(dirs) == 0 {
		t.Fatal("no oracle cases")
	}
	for i, dir := range dirs {
		dir := dir
		ns := fmt.Sprintf("o%d-%d", os.Getpid()%100000, i)
		t.Run(filepath.Base(dir), func(t *testing.T) { oracleCase(t, kube{t: t, cmd: kc, ns: ns}, dir) })
	}
}

func oracleCase(t *testing.T, k kube, dir string) {
	// Without -n: the API server namespace doesn't matter to quotagap.
	args := []string{"-json"}
	if extra, err := os.ReadFile(filepath.Join(dir, "args")); err == nil {
		args = append(args, strings.Fields(string(extra))...)
	}
	out, code := quotagap(t, append(args, dir)...)
	if code != 0 {
		t.Fatalf("quotagap exit %d\n%s", code, out)
	}
	var rep oracleReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil || len(rep.Namespaces) != 1 {
		t.Fatalf("bad report: %v\n%s", err, out)
	}
	tool := map[string]oracleWorkload{}
	for _, w := range rep.Namespaces[0].Workloads {
		tool[w.Object] = w
	}
	finding := map[string][]string{}
	overquota := false
	for _, f := range rep.Findings {
		finding[f.Kind+" "+f.Object] = f.Details
		overquota = overquota || f.Kind == "OVERQUOTA"
	}

	if out, err := k.run(nil, "create", "namespace", k.ns); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	defer k.run(nil, "delete", "namespace", k.ns, "--wait=false")
	if out, err := k.run(nil, "-n", k.ns, "create", "serviceaccount", "default"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}

	objs := readObjects(t, dir)
	for _, o := range objs {
		switch str(o, "kind") {
		case "PriorityClass", "StorageClass":
			data, _ := json.Marshal(o)
			k.run(data, "apply", "-f", "-")
		}
	}
	for _, kind := range []string{"LimitRange", "ResourceQuota"} {
		for _, o := range objs {
			if str(o, "kind") == kind {
				delete(o["metadata"].(map[string]any), "namespace")
				delete(o, "status")
				if out, err := k.create(o); err != nil {
					t.Fatalf("%v: %s", err, out)
				}
			}
		}
	}
	k.setUsed(nil)

	var errs []string
	for _, o := range objs {
		kind := str(o, "kind")
		switch kind {
		case "LimitRange", "ResourceQuota", "PriorityClass", "StorageClass", "Pod", "HorizontalPodAutoscaler":
			continue
		}
		if isHook(o) {
			continue
		}
		delete(o["metadata"].(map[string]any), "namespace")
		ref := kind + "/" + str(o, "metadata", "name")
		if out, err := k.create(o); err != nil {
			t.Logf("object %s refused: %s", ref, out)
			if strings.Contains(out, "exceeded quota") {
				errs = append(errs, out)
			} else if finding["REJECTED "+ref] == nil {
				t.Errorf("%s refused, but quotagap didn't report it: %s", ref, out)
			} else if !strings.Contains(out, finding["REJECTED "+ref][0]) {
				t.Errorf("%s: different reason:\n  server:   %s\n  quotagap: %s", ref, out, finding["REJECTED "+ref][0])
			}
		} else if finding["REJECTED "+ref] != nil && kind == "PersistentVolumeClaim" {
			t.Errorf("%s: quotagap says it is refused, but the API server accepted it", ref)
		}
		if kind == "StatefulSet" {
			w := tool[kind+"/"+str(o, "metadata", "name")]
			vcts, _ := get(o, "spec", "volumeClaimTemplates").([]any)
			for i := 0; i < w.Pods; i++ {
				for _, v := range vcts {
					vm := v.(map[string]any)
					pvc := map[string]any{"apiVersion": "v1", "kind": "PersistentVolumeClaim",
						"metadata": map[string]any{"name": fmt.Sprintf("%s-%s-%d", str(vm, "metadata", "name"), str(o, "metadata", "name"), i)},
						"spec":     vm["spec"]}
					if out, err := k.create(pvc); err != nil {
						t.Logf("claim refused: %s", out)
						if strings.Contains(out, "exceeded quota") {
							errs = append(errs, out)
						} else if !strings.Contains(strings.Join(w.Rejected, "\n"), "volumeClaimTemplate") {
							t.Errorf("claim of %s refused, but quotagap didn't report it: %s", w.Object, out)
						}
					}
				}
			}
		}
	}

	// Steady state.
	n := 0
	for _, o := range objs {
		kind := str(o, "kind")
		ref := kind + "/" + str(o, "metadata", "name")
		w, ok := tool[ref]
		if !ok || (w.Transient != "" && len(w.Rejected) == 0) {
			continue
		}
		for i := 0; i < w.Pods || (i == 0 && len(w.Rejected) > 0); i++ {
			n++
			out, err := k.create(podFrom(o, fmt.Sprintf("steady-%d", n)))
			if len(w.Rejected) > 0 {
				if err == nil {
					t.Errorf("%s: quotagap says pods are refused, but the API server accepted one", ref)
					break
				}
				// The API server reports the first stage that fails:
				// validation, then LimitRanger, then quota.
				stages := [3][]string{}
				for _, d := range w.Rejected {
					switch {
					case strings.Contains(d, "Invalid value"):
						stages[0] = append(stages[0], d)
					case strings.HasPrefix(d, "failed quota:"):
						stages[2] = append(stages[2], d)
					case strings.HasPrefix(d, "volumeClaimTemplate"):
					default:
						stages[1] = append(stages[1], d)
					}
				}
				// Every validation and LimitRanger reason must appear. Of
				// several failing quotas the server names one.
				for i, st := range stages {
					if len(st) == 0 {
						continue
					}
					found := 0
					for _, d := range st {
						if strings.Contains(out, d) {
							found++
						} else if i < 2 {
							t.Errorf("%s: the API server's error doesn't contain quotagap's reason:\n  server:   %s\n  quotagap: %s", ref, out, d)
						}
					}
					if i == 2 && found == 0 {
						t.Errorf("%s: the API server's error names none of quotagap's quota reasons:\n  server:   %s\n  quotagap: %s", ref, out, strings.Join(st, "\n            "))
					}
					break
				}
				t.Logf("%s refused as predicted: %s", ref, out)
				break
			}
			if err != nil {
				errs = append(errs, out)
				if !overquota {
					t.Errorf("%s: the API server refused a steady pod and quotagap reported no OVERQUOTA: %s", ref, out)
				}
			}
		}
	}
	if overquota {
		found := false
		for _, e := range errs {
			found = found || strings.Contains(e, "exceeded quota")
		}
		if !found {
			t.Errorf("quotagap reported OVERQUOTA but the API server accepted every steady pod and object")
		}
		return
	}
	if len(errs) > 0 {
		t.Errorf("the API server refused objects that quotagap didn't report: %v", errs)
	}

	// Extra pods on top of the steady state.
	steady := k.quotaStatus()
	extra := func(o map[string]any, count int, label string) (int, string) {
		accepted := 0
		firstErr := ""
		var names []string
		for i := 0; i < count; i++ {
			name := fmt.Sprintf("%s-%d", label, i)
			out, err := k.create(podFrom(o, name))
			if err != nil {
				if firstErr == "" {
					firstErr = out
				}
				continue
			}
			names = append(names, name)
			accepted++
		}
		if len(names) > 0 {
			if out, err := k.run(nil, append([]string{"-n", k.ns, "delete", "pod", "--wait=false"}, names...)...); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
		}
		k.setUsed(steady)
		return accepted, firstErr
	}
	compare := func(ref, what string, want, got int, details []string, serverErr string) {
		if want != got {
			t.Errorf("%s %s: quotagap says %d extra pods fit, the API server accepted %d (%s)", ref, what, want, got, serverErr)
			return
		}
		if len(details) > 0 && !strings.Contains(serverErr, details[0]) {
			t.Errorf("%s %s: different error:\n  server:   %s\n  quotagap: %s", ref, what, serverErr, details[0])
		}
	}
	for _, o := range objs {
		ref := str(o, "kind") + "/" + str(o, "metadata", "name")
		w, ok := tool[ref]
		if !ok || len(w.Rejected) > 0 {
			continue
		}
		if w.SurgeRoom >= 0 {
			got, e := extra(o, w.Surge, "surge")
			compare(ref, "rollout surge", w.SurgeRoom, got, finding["STUCK "+ref], e)
		}
		if w.ScaleRoom >= 0 {
			got, e := extra(o, w.HPAMax-w.Pods, "scale")
			compare(ref, "autoscaler", w.ScaleRoom, got, finding["HPA "+ref], e)
		}
		if w.Room >= 0 {
			got, e := extra(o, w.Pods, "run")
			compare(ref, w.Transient, w.Room, got, finding["NOROOM "+ref], e)
		}
	}
}
