package main

import (
	"fmt"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Options are the command-line settings that change the result.
type Options struct {
	Namespace string // namespace for objects that don't name one
	Used      string // "", "ignore", "new" or "running"
	Nodes     int    // nodes a DaemonSet runs on
}

type Quota struct {
	Obj   *Object
	Spec  QuotaSpec
	Hard  ResourceList
	Used  ResourceList
	exprs []ScopeExpr
}

type Workload struct {
	Obj            *Object
	Spec           PodSpec
	Steady         int // pods while it runs normally
	Surge          int // extra pods a rollout adds
	MaxUnavailable int
	HPA            *Object
	HPAMax         int
	Transient      string // why its pods only exist for a while: Job, CronJob, helm hook
	PVCs           []PVCTemplate
	Eval           PodEval
	Rejected       []string
	// How many extra pods quota admission accepts on top of the steady
	// state: for a rollout's surge, for the autoscaler's maximum, and for a
	// Job or hook. -1 when not computed.
	SurgeRoom, ScaleRoom, Room int

	rolling        *RollingUpdate // Deployment RollingUpdate settings
	objectRejected bool           // the API server refuses the object itself
}

type Finding struct {
	Kind      string   `json:"kind"`
	Namespace string   `json:"namespace"`
	Object    string   `json:"object"`
	File      string   `json:"file"`
	Line      int      `json:"line"`
	Message   string   `json:"message"`
	Details   []string `json:"details,omitempty"`
}

type QuotaResult struct {
	Quota  *Quota
	Base   ResourceList
	Steady ResourceList
}

type NSResult struct {
	Namespace   string
	Quotas      []*QuotaResult
	LimitRanges []*LimitRange
	Workloads   []*Workload
	Objects     int  // claims and services, which quotas count
	aboutPods   bool // a LimitRange or a quota on pods or compute resources
	Findings    []Finding
	Notes       []string
}

type Result struct {
	DefaultNS     string
	DefaultNSFrom string
	Namespaces    []*NSResult
	Ignored       map[string]int
	Untrusted     []string
	Unchecked     []string
	HasUsed       bool
}

func (r *Result) refuse(format string, args ...any) {
	r.Untrusted = append(r.Untrusted, fmt.Sprintf(format, args...))
}

func hookOf(o *Object) string {
	if h := o.Metadata.Annotations["helm.sh/hook"]; h != "" {
		return "helm hook " + h
	}
	return ""
}

// check groups the objects by namespace and checks each namespace that has a
// ResourceQuota or a LimitRange.
func check(objs []*Object, opt Options) *Result {
	res := &Result{Ignored: map[string]int{}}

	// Which namespace gets objects that don't name one.
	res.DefaultNS = opt.Namespace
	res.DefaultNSFrom = "-n"
	if res.DefaultNS == "" {
		policyNS := map[string]bool{}
		for _, o := range objs {
			if (o.Kind == "ResourceQuota" || o.Kind == "LimitRange") && o.Metadata.Namespace != "" {
				policyNS[o.Metadata.Namespace] = true
			}
		}
		if len(policyNS) == 1 {
			for ns := range policyNS {
				res.DefaultNS = ns
			}
			res.DefaultNSFrom = "the ResourceQuota and LimitRange objects in the input"
		} else {
			res.DefaultNS = "default"
			res.DefaultNSFrom = "the Kubernetes default"
		}
	}

	byNS := map[string][]*Object{}
	var order []string
	seen := map[string]*Object{}
	for _, o := range objs {
		if info, ok := knownKinds[o.Kind]; ok && o.builtin() && !info.namespaced {
			res.Ignored[o.Kind]++
			continue
		}
		ns := o.Metadata.Namespace
		if ns == "" {
			ns = res.DefaultNS
		}
		key := ns + "/" + o.group() + "/" + o.Kind + "/" + o.Metadata.Name
		if prev, ok := seen[key]; ok {
			res.refuse("%s %s in namespace %s appears twice (%s and %s); was the same output concatenated twice?", o.Kind, o.Metadata.Name, ns, prev.Pos(), o.Pos())
			continue
		}
		seen[key] = o
		if _, ok := byNS[ns]; !ok {
			order = append(order, ns)
		}
		byNS[ns] = append(byNS[ns], o)
	}
	sort.Strings(order)

	checked := 0
	withPolicy := 0
	for _, ns := range order {
		r := checkNamespace(ns, byNS[ns], opt, res)
		if r == nil {
			n := 0
			for _, o := range byNS[ns] {
				switch o.Kind {
				case "Pod", "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "ReplicationController", "Job", "CronJob":
					n++
				}
			}
			if n > 0 {
				res.Unchecked = append(res.Unchecked, fmt.Sprintf("namespace %s has %s but no ResourceQuota or LimitRange in the input", ns, plural(n, "workload", "workloads")))
			}
			continue
		}
		withPolicy++
		if len(r.Workloads) > 0 || (r.Objects > 0 && !r.aboutPods) {
			checked++
		}
		res.Namespaces = append(res.Namespaces, r)
	}
	if len(res.Untrusted) > 0 {
		return res
	}
	if withPolicy == 0 {
		res.refuse("no ResourceQuota or LimitRange in the input, so there is nothing to check against; add the namespace's policy, for example the output of kubectl get resourcequota,limitrange -n NAMESPACE -o yaml")
		return res
	}
	if checked == 0 {
		var names []string
		for _, r := range res.Namespaces {
			names = append(names, r.Namespace)
		}
		msg := fmt.Sprintf("no workloads in namespace %s, where the ResourceQuota or LimitRange is", strings.Join(names, ", "))
		var others []string
		for _, ns := range order {
			found := false
			for _, n := range names {
				found = found || n == ns
			}
			if !found {
				others = append(others, ns)
			}
		}
		if len(others) > 0 {
			msg += fmt.Sprintf("; the workloads are in namespace %s (use -n to put objects without a namespace into the right one)", strings.Join(others, ", "))
		}
		res.refuse("%s", msg)
	}
	return res
}

func decodeSpec(o *Object, v any, res *Result) bool {
	if o.Spec.Kind == 0 {
		res.refuse("%s: %s has no spec", o.Pos(), o.Ref())
		return false
	}
	if err := o.Spec.Decode(v); err != nil {
		res.refuse("%s: %s: can't read the spec: %s", o.Pos(), o.Ref(), cleanYAMLError(err))
		return false
	}
	return true
}

func hasPodTemplate(n *yaml.Node) bool {
	if n.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i].Value, n.Content[i+1]
		if k == "template" || k == "jobTemplate" || k == "containers" {
			return true
		}
		if v.Kind == yaml.MappingNode && (k == "spec" || k == "workloadRef") && hasPodTemplate(v) {
			return true
		}
	}
	return false
}

func checkNamespace(ns string, objs []*Object, opt Options, res *Result) *NSResult {
	r := &NSResult{Namespace: ns}
	var quotas []*Quota
	for _, o := range objs {
		if !o.builtin() {
			continue
		}
		switch o.Kind {
		case "LimitRange":
			var spec LimitRangeSpec
			if !decodeSpec(o, &spec, res) {
				continue
			}
			if len(spec.Limits) == 0 {
				res.refuse("%s: LimitRange %s has no limits", o.Pos(), o.Metadata.Name)
				continue
			}
			lr := &LimitRange{Obj: o}
			types := map[string]bool{}
			for _, it := range spec.Limits {
				if types[it.Type] {
					res.refuse("%s: LimitRange %s has two items of type %s, which the API server refuses", o.Pos(), o.Metadata.Name, it.Type)
				}
				types[it.Type] = true
				switch it.Type {
				case "Container", "Pod", "PersistentVolumeClaim":
				default:
					res.refuse("%s: LimitRange %s has an item of type %q, which quotagap doesn't know", o.Pos(), o.Metadata.Name, it.Type)
				}
				if len(it.Max)+len(it.Min)+len(it.Default)+len(it.DefaultRequest)+len(it.MaxLimitRequestRatio) == 0 {
					res.refuse("%s: LimitRange %s has an item of type %s that sets nothing; the file may have been cut off", o.Pos(), o.Metadata.Name, it.Type)
				}
				lr.Items = append(lr.Items, defaultLimitRangeItem(it))
			}
			r.LimitRanges = append(r.LimitRanges, lr)
		case "ResourceQuota":
			q := &Quota{Obj: o}
			if !decodeSpec(o, &q.Spec, res) {
				continue
			}
			if len(q.Spec.Hard) == 0 {
				res.refuse("%s: ResourceQuota %s has no spec.hard", o.Pos(), o.Metadata.Name)
				continue
			}
			q.Hard = q.Spec.Hard
			if o.Status.Kind != 0 {
				var st QuotaStatus
				if err := o.Status.Decode(&st); err != nil {
					res.refuse("%s: ResourceQuota %s: can't read the status: %s", o.Pos(), o.Metadata.Name, cleanYAMLError(err))
					continue
				}
				q.Used = st.Used
				if len(st.Used) > 0 {
					res.HasUsed = true
				}
			}
			for _, s := range q.Spec.Scopes {
				q.exprs = append(q.exprs, ScopeExpr{ScopeName: s, Operator: "Exists"})
			}
			if q.Spec.ScopeSelector != nil {
				q.exprs = append(q.exprs, q.Spec.ScopeSelector.MatchExpressions...)
			}
			for _, e := range q.exprs {
				switch e.ScopeName {
				case "Terminating", "NotTerminating", "BestEffort", "NotBestEffort", "PriorityClass":
				default:
					res.refuse("%s: ResourceQuota %s uses scope %s, which quotagap doesn't support yet", o.Pos(), o.Metadata.Name, e.ScopeName)
				}
			}
			quotas = append(quotas, q)
		}
	}
	sort.Slice(r.LimitRanges, func(i, j int) bool {
		return r.LimitRanges[i].Obj.Metadata.Name < r.LimitRanges[j].Obj.Metadata.Name
	})
	if len(quotas) == 0 && len(r.LimitRanges) == 0 {
		return nil
	}
	for _, lr := range r.LimitRanges {
		for _, it := range lr.Items {
			r.aboutPods = r.aboutPods || it.Type != "PersistentVolumeClaim"
		}
	}
	for _, q := range quotas {
		for k := range q.Hard {
			_, _, compute := computeKey(k)
			r.aboutPods = r.aboutPods || compute || k == "pods" || k == "count/pods"
		}
	}
	if len(r.LimitRanges) > 1 {
		r.Notes = append(r.Notes, fmt.Sprintf("%d LimitRanges in this namespace: when two set a default for the same resource, the API server's order decides which applies; quotagap applies them in name order", len(r.LimitRanges)))
	}

	hpas := map[string]*Object{}
	hpaSpec := map[string]HPASpec{}
	for _, o := range objs {
		if o.Kind == "HorizontalPodAutoscaler" && o.builtin() {
			var s HPASpec
			if !decodeSpec(o, &s, res) {
				continue
			}
			if s.MaxReplicas < 1 || s.ScaleTargetRef.Kind == "" || s.ScaleTargetRef.Name == "" {
				res.refuse("%s: HorizontalPodAutoscaler %s has no scaleTargetRef or maxReplicas; the file may be cut off", o.Pos(), o.Metadata.Name)
				continue
			}
			key := s.ScaleTargetRef.Kind + "/" + s.ScaleTargetRef.Name
			hpas[key] = o
			hpaSpec[key] = s
		}
	}

	var pvcs []*Object
	var services []*Object
	counts := map[string]int{}
	for _, o := range objs {
		hook := hookOf(o)
		if !o.builtin() {
			if hasPodTemplate(&o.Spec) {
				res.refuse("%s: %s (%s) looks like it creates pods, but quotagap can't count custom resources", o.Pos(), o.Ref(), o.APIVersion)
			} else {
				res.Ignored[o.Kind]++
			}
			continue
		}
		if hook == "" && o.Kind != "Pod" {
			counts[knownKinds[o.Kind].resource]++
		}
		w := &Workload{Obj: o, Transient: hook, SurgeRoom: -1, ScaleRoom: -1, Room: -1}
		var ws WorkloadSpec
		switch o.Kind {
		case "PersistentVolumeClaim":
			if hook == "" {
				pvcs = append(pvcs, o)
				r.Objects++
			}
			continue
		case "Service":
			if hook == "" {
				services = append(services, o)
				r.Objects++
			}
			continue
		case "Pod":
			if !decodeSpec(o, &w.Spec, res) {
				continue
			}
			w.Steady = 1
		case "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "ReplicationController", "Job", "CronJob":
			if !decodeSpec(o, &ws, res) {
				continue
			}
			if o.Kind == "CronJob" {
				if ws.JobTemplate == nil {
					res.refuse("%s: CronJob %s has no jobTemplate", o.Pos(), o.Metadata.Name)
					continue
				}
				if w.Transient == "" {
					w.Transient = "CronJob"
				}
				if ws.ConcurrencyPolicy == "" || ws.ConcurrencyPolicy == "Allow" {
					r.Notes = append(r.Notes, fmt.Sprintf("CronJob %s allows runs to overlap (concurrencyPolicy Allow); quotagap counts one run", o.Metadata.Name))
				}
				ws = ws.JobTemplate.Spec
			}
			if ws.Template == nil {
				res.refuse("%s: %s has no pod template", o.Pos(), o.Ref())
				continue
			}
			w.Spec = ws.Template.Spec
			w.Steady = replicas(ws.Replicas)
			switch o.Kind {
			case "Job", "CronJob":
				if w.Transient == "" {
					w.Transient = "Job"
				}
				p := replicas(ws.Parallelism)
				if ws.Completions != nil && *ws.Completions < p {
					p = *ws.Completions
				}
				w.Steady = p
			case "Deployment":
				if ws.Strategy.Type == "" || ws.Strategy.Type == "RollingUpdate" {
					ru := &RollingUpdate{}
					if ws.Strategy.RollingUpdate != nil {
						ru = ws.Strategy.RollingUpdate
					}
					w.rolling = ru
					if ru.MaxSurge.set && !ru.MaxSurge.isPct && ru.MaxSurge.n == 0 && ru.MaxUnavailable.set && !ru.MaxUnavailable.isPct && ru.MaxUnavailable.n == 0 {
						w.Rejected = append(w.Rejected, "spec.strategy.rollingUpdate.maxUnavailable: Invalid value: 0: may not be 0 when `maxSurge` is 0")
						w.objectRejected = true
					}
				}
			case "StatefulSet":
				w.PVCs = ws.VolumeClaimTemplates
			case "DaemonSet":
				if len(quotas) > 0 && opt.Nodes == 0 {
					res.refuse("%s: DaemonSet %s runs one pod per node; pass -nodes N to say how many nodes it runs on", o.Pos(), o.Metadata.Name)
					continue
				}
				w.Steady = opt.Nodes
				if ws.UpdateStrategy.Type == "" || ws.UpdateStrategy.Type == "RollingUpdate" {
					var ru RollingUpdate
					if ws.UpdateStrategy.RollingUpdate != nil {
						ru = *ws.UpdateStrategy.RollingUpdate
					}
					w.Surge = ru.MaxSurge.scaled(opt.Nodes, "0", true)
					w.MaxUnavailable = ru.MaxUnavailable.scaled(opt.Nodes, "1", false)
				}
			}
		default:
			continue
		}
		if len(w.Spec.Containers) == 0 {
			res.refuse("%s: %s has no containers", o.Pos(), o.Ref())
			continue
		}
		bad := false
		for _, c := range append(append([]Container{}, w.Spec.InitContainers...), w.Spec.Containers...) {
			if c.Name == "" || c.Image == "" {
				res.refuse("%s: %s has a container without a name or an image; the file may be cut off", o.Pos(), o.Ref())
				bad = true
				break
			}
		}
		if bad {
			continue
		}
		if w.Spec.Resources != nil {
			res.refuse("%s: %s sets pod-level resources (spec.resources), which quotagap doesn't support yet", o.Pos(), o.Ref())
			continue
		}
		if s, ok := hpaSpec[o.Kind+"/"+o.Metadata.Name]; ok && w.Transient == "" {
			w.HPA = hpas[o.Kind+"/"+o.Metadata.Name]
			min := replicas(s.MinReplicas)
			if min > w.Steady {
				w.Steady = min
			}
			w.HPAMax = s.MaxReplicas
		}
		// Surge and maxUnavailable resolve against the replicas the
		// Deployment runs with, after the autoscaler's minimum.
		if ru := w.rolling; ru != nil {
			w.Surge = ru.MaxSurge.scaled(w.Steady, "25%", true)
			w.MaxUnavailable = ru.MaxUnavailable.scaled(w.Steady, "25%", false)
			if w.Surge == 0 && w.MaxUnavailable == 0 {
				w.MaxUnavailable = 1 // the controller does this when both round to 0
			}
		}
		r.Workloads = append(r.Workloads, w)
	}
	for key, o := range hpas {
		found := false
		for _, w := range r.Workloads {
			found = found || w.Obj.Kind+"/"+w.Obj.Metadata.Name == key
		}
		if !found {
			r.Notes = append(r.Notes, fmt.Sprintf("HorizontalPodAutoscaler %s targets %s, which isn't in the input", o.Metadata.Name, key))
		}
	}

	// What admission does with one pod of each workload.
	for _, w := range r.Workloads {
		w.Eval = evalPod(w.Spec, r.LimitRanges)
		w.Rejected = append(w.Rejected, w.Eval.Rejections...)
		for _, q := range quotas {
			if q.matches(w.Eval) {
				if msg := quotaConstraint(w.Eval, q.Hard); msg != "" {
					w.Rejected = append(w.Rejected, fmt.Sprintf("failed quota: %s: %s", q.Obj.Metadata.Name, msg))
				}
			}
		}
		for _, n := range w.Eval.Notes {
			r.Notes = append(r.Notes, w.Obj.Ref()+": "+n)
		}
		for _, t := range w.PVCs {
			for _, msg := range checkPVCLimits(t.Spec, r.LimitRanges) {
				w.Rejected = append(w.Rejected, fmt.Sprintf("volumeClaimTemplate %s: %s", t.Metadata.Name, msg))
			}
		}
		if len(w.Rejected) > 0 {
			what := "Every pod it creates is refused"
			if w.objectRejected {
				what = "The API server refuses the object itself"
			}
			if w.Transient != "" {
				what = fmt.Sprintf("Every pod it creates (%s) is refused", w.Transient)
			}
			r.Findings = append(r.Findings, Finding{
				Kind: "REJECTED", Namespace: ns, Object: w.Obj.Ref(), File: w.Obj.File, Line: w.Obj.Line,
				Message: what + " when it is created:",
				Details: w.Rejected,
			})
		}
	}
	for _, o := range pvcs {
		var spec PVCSpec
		if !decodeSpec(o, &spec, res) {
			continue
		}
		if msgs := checkPVCLimits(spec, r.LimitRanges); len(msgs) > 0 {
			r.Findings = append(r.Findings, Finding{
				Kind: "REJECTED", Namespace: ns, Object: o.Ref(), File: o.File, Line: o.Line,
				Message: "The claim is refused when it is created:", Details: msgs,
			})
		}
	}

	if len(res.Untrusted) > 0 {
		return r
	}

	// Quota usage at steady state.
	running := opt.Used == "running"
	for _, q := range quotas {
		qr := &QuotaResult{Quota: q, Base: ResourceList{}, Steady: ResourceList{}}
		if opt.Used == "new" || running {
			for k, v := range q.Used {
				qr.Base[k] = v
			}
		}
		for k, v := range qr.Base {
			qr.Steady[k] = v
		}
		if !running {
			if len(q.exprs) == 0 {
				addObjectUsage(qr.Steady, q.Hard, counts, pvcs, services, r.Workloads, res)
			}
			for _, w := range r.Workloads {
				if len(w.Rejected) > 0 || w.Transient != "" || !q.matches(w.Eval) {
					continue
				}
				for k, v := range podUsage(w.Eval, q.Hard) {
					qr.Steady[k] = qr.Steady[k].Add(v.Mul(int64(w.Steady)))
				}
			}
		}
		r.Quotas = append(r.Quotas, qr)
	}

	over := map[*Quota]bool{}
	for _, qr := range r.Quotas {
		var exceeded []string
		for _, k := range sortedKeys(qr.Quota.Hard) {
			if s, ok := qr.Steady[k]; ok && s.Cmp(qr.Quota.Hard[k]) > 0 {
				exceeded = append(exceeded, fmt.Sprintf("%s: needs %s, hard limit %s", k, s, qr.Quota.Hard[k]))
			}
		}
		if len(exceeded) == 0 {
			continue
		}
		over[qr.Quota] = true
		msg := "The workloads need more than the quota allows while they all run, so some pods or objects are never created:"
		if running {
			msg = "status.used is already over the quota, so no new pod that counts against it can be created:"
		}
		details := exceeded
		if !running {
			details = append(details, contributors(qr.Quota, r.Workloads)...)
		}
		q := qr.Quota.Obj
		r.Findings = append(r.Findings, Finding{
			Kind: "OVERQUOTA", Namespace: ns, Object: q.Ref(), File: q.File, Line: q.Line,
			Message: msg, Details: details,
		})
	}

	// Pods that come on top of the steady state.
	for _, w := range r.Workloads {
		if len(w.Rejected) > 0 {
			continue
		}
		blocked := false
		for _, qr := range r.Quotas {
			blocked = blocked || (over[qr.Quota] && qr.Quota.matches(w.Eval))
		}
		if blocked {
			continue
		}
		switch {
		case w.Transient != "":
			n, why := fits(w.Eval, r.Quotas, w.Steady)
			w.Room = n
			if n < w.Steady {
				what := fmt.Sprintf("Its pods (%s) don't fit next to the running workloads: no pod can be created.", w.Transient)
				if n > 0 {
					what = fmt.Sprintf("Its pods (%s) don't fit next to the running workloads: %d of %d can run at once.", w.Transient, n, w.Steady)
				}
				r.Findings = append(r.Findings, Finding{
					Kind: "NOROOM", Namespace: ns, Object: w.Obj.Ref(), File: w.Obj.File, Line: w.Obj.Line,
					Message: what, Details: []string{why},
				})
			}
		default:
			if w.Surge > 0 {
				n, why := fits(w.Eval, r.Quotas, w.Surge)
				w.SurgeRoom = n
				if n == 0 {
					if w.Obj.Kind == "DaemonSet" {
						// With maxSurge above 0 the DaemonSet controller keeps
						// an available old pod until its replacement is ready.
						r.Findings = append(r.Findings, Finding{
							Kind: "STUCK", Namespace: ns, Object: w.Obj.Ref(), File: w.Obj.File, Line: w.Obj.Line,
							Message: fmt.Sprintf("A rolling update can't finish: with maxSurge %d the DaemonSet controller starts a new pod on a node before removing the old one, and the quota has no room for it. The old pods keep running.", w.Surge),
							Details: []string{why},
						})
					} else if w.MaxUnavailable == 0 {
						r.Findings = append(r.Findings, Finding{
							Kind: "STUCK", Namespace: ns, Object: w.Obj.Ref(), File: w.Obj.File, Line: w.Obj.Line,
							Message: fmt.Sprintf("A rolling update can't finish: it must add a pod before removing one (maxSurge %d, maxUnavailable 0 at %s), and the quota has no room for it. The old pods keep running and the rollout waits until it times out.", w.Surge, plural(w.Steady, "replica", "replicas")),
							Details: []string{why},
						})
					} else {
						r.Notes = append(r.Notes, fmt.Sprintf("%s: a rolling update has no room for a surge pod, so it removes up to %d old pods before starting new ones", w.Obj.Ref(), w.MaxUnavailable))
					}
				}
			}
			if w.HPAMax > w.Steady {
				extra := w.HPAMax - w.Steady
				n, why := fits(w.Eval, r.Quotas, extra)
				w.ScaleRoom = n
				if n < extra {
					r.Findings = append(r.Findings, Finding{
						Kind: "HPA", Namespace: ns, Object: w.Obj.Ref(), File: w.Obj.File, Line: w.Obj.Line,
						Message: fmt.Sprintf("HorizontalPodAutoscaler %s can scale it to %d replicas, but the quota stops it at %d.", w.HPA.Metadata.Name, w.HPAMax, w.Steady+n),
						Details: []string{why},
					})
				}
			}
		}
	}
	sort.SliceStable(r.Findings, func(i, j int) bool { return kindOrder(r.Findings[i].Kind) < kindOrder(r.Findings[j].Kind) })
	return r
}

func kindOrder(k string) int {
	return strings.Index("REJECTED OVERQUOTA STUCK HPA NOROOM", k)
}

func replicas(p *int) int {
	if p == nil {
		return 1
	}
	return *p
}

func (q *Quota) matches(pe PodEval) bool {
	for _, e := range q.exprs {
		var ok bool
		switch e.ScopeName {
		case "Terminating":
			ok = pe.Terminating
		case "NotTerminating":
			ok = !pe.Terminating
		case "BestEffort":
			ok = pe.BestEffort
		case "NotBestEffort":
			ok = !pe.BestEffort
		case "PriorityClass":
			in := false
			for _, v := range e.Values {
				in = in || v == pe.Priority
			}
			switch e.Operator {
			case "In":
				ok = in
			case "NotIn":
				ok = !in
			case "Exists":
				ok = pe.Priority != ""
			case "DoesNotExist":
				ok = pe.Priority == ""
			}
		}
		if e.ScopeName != "PriorityClass" && e.Operator != "" && e.Operator != "Exists" {
			ok = false
		}
		if !ok {
			return false
		}
	}
	return true
}

// fits returns how many of n more pods quota admission accepts on top of the
// steady state, and the error the first refused one would get.
func fits(pe PodEval, qrs []*QuotaResult, n int) (int, string) {
	best := n
	why := ""
	for _, qr := range qrs {
		if !qr.Quota.matches(pe) {
			continue
		}
		use := podUsage(pe, qr.Quota.Hard)
		for _, k := range sortedKeys(use) {
			v := use[k]
			if v.Sign() <= 0 {
				continue
			}
			free := qr.Quota.Hard[k].Sub(qr.Steady[k])
			c := 0
			if free.Sign() > 0 {
				c = int(min64(free.Div(v), int64(n)))
			}
			if c < best {
				best = c
				why = exceededMessage(qr, use, c)
			}
		}
	}
	return best, why
}

func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

// exceededMessage writes the API server's "exceeded quota" error for the pod
// after the first `admitted` ones.
func exceededMessage(qr *QuotaResult, use ResourceList, admitted int) string {
	var req, used, lim []string
	for _, k := range sortedKeys(use) {
		u := qr.Steady[k].Add(use[k].Mul(int64(admitted)))
		if u.Add(use[k]).Cmp(qr.Quota.Hard[k]) > 0 {
			req = append(req, k+"="+use[k].String())
			used = append(used, k+"="+u.String())
			lim = append(lim, k+"="+qr.Quota.Hard[k].String())
		}
	}
	return fmt.Sprintf("exceeded quota: %s, requested: %s, used: %s, limited: %s",
		qr.Quota.Obj.Metadata.Name, strings.Join(req, ","), strings.Join(used, ","), strings.Join(lim, ","))
}

func contributors(q *Quota, ws []*Workload) []string {
	var out []string
	for _, w := range ws {
		if len(w.Rejected) > 0 || w.Transient != "" || !q.matches(w.Eval) || w.Steady == 0 {
			continue
		}
		use := podUsage(w.Eval, q.Hard)
		var parts []string
		for _, k := range sortedKeys(use) {
			if k == "pods" || k == "count/pods" {
				continue
			}
			parts = append(parts, k+"="+use[k].String())
		}
		line := fmt.Sprintf("%s: %d pod(s)", w.Obj.Ref(), w.Steady)
		if len(parts) > 0 {
			line += " x " + strings.Join(parts, ", ")
		}
		out = append(out, line)
	}
	return out
}

// addObjectUsage counts objects, claims and services for quotas without
// scopes.
func addObjectUsage(u, hard ResourceList, counts map[string]int, pvcs, services []*Object, ws []*Workload, res *Result) {
	inc := func(k string, v Quantity) {
		if _, ok := hard[k]; ok {
			u[k] = u[k].Add(v)
		}
	}
	for resource, n := range counts {
		inc("count/"+resource, Q(fmt.Sprint(n)))
		switch resource {
		case "configmaps", "secrets", "replicationcontrollers", "resourcequotas", "persistentvolumeclaims", "services":
			inc(resource, Q(fmt.Sprint(n)))
		}
	}
	claim := func(spec PVCSpec, times int) {
		n := Q(fmt.Sprint(times))
		inc("requests.storage", zero())
		if s, ok := spec.Resources.Requests["storage"]; ok {
			inc("requests.storage", s.Mul(int64(times)))
			if spec.StorageClassName != nil {
				inc(*spec.StorageClassName+".storageclass.storage.k8s.io/requests.storage", s.Mul(int64(times)))
			}
		}
		if spec.StorageClassName != nil {
			inc(*spec.StorageClassName+".storageclass.storage.k8s.io/persistentvolumeclaims", n)
		}
	}
	for _, o := range pvcs {
		var spec PVCSpec
		if err := o.Spec.Decode(&spec); err == nil {
			claim(spec, 1)
		}
	}
	for _, w := range ws {
		if w.Obj.Kind != "StatefulSet" || len(w.Rejected) > 0 {
			continue
		}
		for _, t := range w.PVCs {
			claim(t.Spec, w.Steady)
			inc("persistentvolumeclaims", Q(fmt.Sprint(w.Steady)))
			inc("count/persistentvolumeclaims", Q(fmt.Sprint(w.Steady)))
		}
	}
	for _, o := range services {
		var spec ServiceSpec
		if err := o.Spec.Decode(&spec); err != nil {
			res.refuse("%s: %s: can't read the spec: %s", o.Pos(), o.Ref(), cleanYAMLError(err))
			continue
		}
		if len(spec.Ports) == 0 && spec.Type != "ExternalName" && spec.ClusterIP != "None" {
			res.refuse("%s: Service %s has no ports; the file may be cut off", o.Pos(), o.Metadata.Name)
			continue
		}
		switch spec.Type {
		case "LoadBalancer":
			inc("services.loadbalancers", Q("1"))
			inc("services.nodeports", Q(fmt.Sprint(len(spec.Ports))))
		case "NodePort":
			inc("services.nodeports", Q(fmt.Sprint(len(spec.Ports))))
		}
	}
}
