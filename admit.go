package main

import (
	"fmt"
	"sort"
	"strings"
)

// LimitRange is a LimitRange object after the API server's defaulting.
type LimitRange struct {
	Obj   *Object
	Items []LimitRangeItem
}

// defaultLimitRangeItem does what the API server does when a LimitRange is
// created: for Container items, a missing default limit comes from max, a
// missing default request from the default limit, then from min.
func defaultLimitRangeItem(it LimitRangeItem) LimitRangeItem {
	if it.Type != "Container" {
		return it
	}
	if it.Default == nil {
		it.Default = ResourceList{}
	} else {
		it.Default = it.Default.clone()
	}
	if it.DefaultRequest == nil {
		it.DefaultRequest = ResourceList{}
	} else {
		it.DefaultRequest = it.DefaultRequest.clone()
	}
	for k, v := range it.Max {
		if _, ok := it.Default[k]; !ok {
			it.Default[k] = v
		}
	}
	for k, v := range it.Default {
		if _, ok := it.DefaultRequest[k]; !ok {
			it.DefaultRequest[k] = v
		}
	}
	for k, v := range it.Min {
		if _, ok := it.DefaultRequest[k]; !ok {
			it.DefaultRequest[k] = v
		}
	}
	return it
}

// EvalContainer is a container after defaulting.
type EvalContainer struct {
	Name    string
	Field   string // spec.containers[0] or spec.initContainers[0]
	Init    bool
	Sidecar bool
	Req     ResourceList
	Lim     ResourceList
}

// PodEval is what the API server would make of one pod from a template.
type PodEval struct {
	Containers  []EvalContainer
	Req, Lim    ResourceList // pod totals, as quota counts them
	Rejections  []string     // LimitRanger and validation errors; every pod is refused
	Defaulted   []string     // what LimitRanger filled in
	BestEffort  bool
	Terminating bool
	Priority    string
	Notes       []string
}

func sortedKeys(r ResourceList) []string {
	keys := make([]string, 0, len(r))
	for k := range r {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// evalPod applies Pod defaulting and LimitRanger to a pod spec, then checks
// what LimitRanger and Pod validation check.
func evalPod(spec PodSpec, lrs []*LimitRange) PodEval {
	var pe PodEval
	add := func(list []Container, init bool) {
		for i, c := range list {
			field := fmt.Sprintf("spec.containers[%d]", i)
			if init {
				field = fmt.Sprintf("spec.initContainers[%d]", i)
			}
			req := c.Resources.Requests.clone()
			lim := c.Resources.Limits.clone()
			// Pod defaulting: a limit with no request sets the request.
			for _, k := range sortedKeys(lim) {
				if _, ok := req[k]; !ok {
					req[k] = lim[k]
				}
			}
			pe.Containers = append(pe.Containers, EvalContainer{
				Name: c.Name, Field: field, Init: init,
				Sidecar: init && c.RestartPolicy == "Always",
				Req:     req, Lim: lim,
			})
		}
	}
	add(spec.InitContainers, true)
	add(spec.Containers, false)

	// LimitRanger fills in what is still missing, LimitRange by LimitRange.
	for _, lr := range lrs {
		for _, it := range lr.Items {
			if it.Type != "Container" {
				continue
			}
			for ci := range pe.Containers {
				c := &pe.Containers[ci]
				for _, k := range sortedKeys(it.Default) {
					if _, ok := c.Lim[k]; !ok {
						c.Lim[k] = it.Default[k]
						pe.Defaulted = append(pe.Defaulted, fmt.Sprintf("%s limit %s for container %s from LimitRange %s", k, it.Default[k], c.Name, lr.Obj.Metadata.Name))
					}
				}
				for _, k := range sortedKeys(it.DefaultRequest) {
					if _, ok := c.Req[k]; !ok {
						c.Req[k] = it.DefaultRequest[k]
						pe.Defaulted = append(pe.Defaulted, fmt.Sprintf("%s request %s for container %s from LimitRange %s", k, it.DefaultRequest[k], c.Name, lr.Obj.Metadata.Name))
					}
				}
			}
		}
	}

	// Pod validation: a request above its limit.
	for _, c := range pe.Containers {
		for _, k := range sortedKeys(c.Req) {
			if l, ok := c.Lim[k]; ok && c.Req[k].Cmp(l) > 0 {
				pe.Rejections = append(pe.Rejections, fmt.Sprintf("%s.resources.requests: Invalid value: %q: must be less than or equal to %s limit of %s", c.Field, c.Req[k].String(), k, l))
			}
		}
	}

	pe.Req, pe.Lim = podTotals(pe.Containers)
	for _, k := range sortedKeys(spec.Overhead) {
		pe.Req[k] = pe.Req[k].Add(spec.Overhead[k])
		if _, ok := pe.Lim[k]; ok {
			pe.Lim[k] = pe.Lim[k].Add(spec.Overhead[k])
		}
	}
	if spec.RuntimeClassName != "" && spec.Overhead == nil {
		pe.Notes = append(pe.Notes, fmt.Sprintf("runtimeClassName %s may add pod overhead that isn't counted", spec.RuntimeClassName))
	}

	// LimitRanger validation.
	for _, lr := range lrs {
		for _, it := range lr.Items {
			switch it.Type {
			case "Container":
				for _, c := range pe.Containers {
					pe.Rejections = append(pe.Rejections, limitViolations("Container", it, c.Req, c.Lim)...)
				}
			case "Pod":
				pe.Rejections = append(pe.Rejections, limitViolations("Pod", it, pe.Req, podLimitsIfAll(pe.Containers))...)
			}
		}
	}

	pe.BestEffort = true
	for _, c := range pe.Containers {
		for _, k := range []string{"cpu", "memory"} {
			if _, ok := c.Req[k]; ok {
				pe.BestEffort = false
			}
			if _, ok := c.Lim[k]; ok {
				pe.BestEffort = false
			}
		}
	}
	pe.Terminating = spec.ActiveDeadlineSeconds != nil
	pe.Priority = spec.PriorityClassName
	return pe
}

// podTotals adds up requests and limits the way Kubernetes counts a pod:
// regular containers and sidecars (init containers with restartPolicy
// Always) run together, and each other init container runs alone next to the
// sidecars started before it. The pod needs the larger of the two.
func podTotals(cs []EvalContainer) (ResourceList, ResourceList) {
	total := func(get func(EvalContainer) ResourceList) ResourceList {
		sum := ResourceList{}
		sidecars := ResourceList{}
		initMax := ResourceList{}
		for _, c := range cs {
			r := get(c)
			switch {
			case !c.Init:
				for k, v := range r {
					sum[k] = sum[k].Add(v)
				}
			case c.Sidecar:
				for k, v := range r {
					sidecars[k] = sidecars[k].Add(v)
				}
				for k, v := range sidecars {
					initMax[k] = maxQ(initMax[k], v)
				}
			default:
				keys := map[string]bool{}
				for k := range r {
					keys[k] = true
				}
				for k := range sidecars {
					keys[k] = true
				}
				for k := range keys {
					initMax[k] = maxQ(initMax[k], r[k].Add(sidecars[k]))
				}
			}
		}
		for k, v := range sidecars {
			sum[k] = sum[k].Add(v)
		}
		for k, v := range initMax {
			sum[k] = maxQ(sum[k], v)
		}
		return sum
	}
	return total(func(c EvalContainer) ResourceList { return c.Req }), total(func(c EvalContainer) ResourceList { return c.Lim })
}

// podLimitsIfAll returns pod limits only for resources every container
// limits; a pod with an unlimited container has no pod limit for it.
func podLimitsIfAll(cs []EvalContainer) ResourceList {
	_, lim := podTotals(cs)
	out := ResourceList{}
	for k, v := range lim {
		all := true
		for _, c := range cs {
			if _, ok := c.Lim[k]; !ok {
				all = false
			}
		}
		if all {
			out[k] = v
		}
	}
	return out
}

// limitViolations checks min, max and maxLimitRequestRatio of one item, with
// LimitRanger's wording.
func limitViolations(typ string, it LimitRangeItem, req, lim ResourceList) []string {
	var out []string
	for _, k := range sortedKeys(it.Min) {
		min := it.Min[k]
		r, hasR := req[k]
		l, hasL := lim[k]
		if !hasR {
			out = append(out, fmt.Sprintf("minimum %s usage per %s is %s.  No request is specified", k, typ, min))
		} else if r.Cmp(min) < 0 {
			out = append(out, fmt.Sprintf("minimum %s usage per %s is %s, but request is %s", k, typ, min, r))
		}
		if hasL && l.Cmp(min) < 0 {
			out = append(out, fmt.Sprintf("minimum %s usage per %s is %s, but limit is %s", k, typ, min, l))
		}
	}
	for _, k := range sortedKeys(it.Max) {
		max := it.Max[k]
		l, hasL := lim[k]
		if !hasL {
			out = append(out, fmt.Sprintf("maximum %s usage per %s is %s.  No limit is specified", k, typ, max))
		} else if l.Cmp(max) > 0 {
			out = append(out, fmt.Sprintf("maximum %s usage per %s is %s, but limit is %s", k, typ, max, l))
		}
	}
	for _, k := range sortedKeys(it.MaxLimitRequestRatio) {
		ratio := it.MaxLimitRequestRatio[k]
		r, hasR := req[k]
		l, hasL := lim[k]
		if !hasR || r.IsZero() {
			out = append(out, fmt.Sprintf("%s max limit to request ratio per %s is %s, but no request is specified or request is 0", k, typ, ratio))
			continue
		}
		if !hasL || l.IsZero() {
			out = append(out, fmt.Sprintf("%s max limit to request ratio per %s is %s, but no limit is specified or limit is 0", k, typ, ratio))
			continue
		}
		if l.Ratio(r) > ratio.Ratio(Q("1")) {
			out = append(out, fmt.Sprintf("%s max limit to request ratio per %s is %s, but provided ratio is %f", k, typ, ratio, l.Ratio(r)))
		}
	}
	return out
}

// checkPVCLimits checks a claim's storage request against PersistentVolumeClaim
// items of the LimitRanges.
func checkPVCLimits(spec PVCSpec, lrs []*LimitRange) []string {
	var out []string
	req := spec.Resources.Requests
	lim := spec.Resources.Limits
	for _, lr := range lrs {
		for _, it := range lr.Items {
			if it.Type == "PersistentVolumeClaim" {
				// For claims only min and max apply; a missing limit is fine.
				item := LimitRangeItem{Min: it.Min}
				out = append(out, limitViolations("PersistentVolumeClaim", item, req, lim)...)
				for _, k := range sortedKeys(it.Max) {
					if r, ok := req[k]; ok && r.Cmp(it.Max[k]) > 0 {
						out = append(out, fmt.Sprintf("maximum %s usage per PersistentVolumeClaim is %s, but request is %s", k, it.Max[k], r))
					}
				}
			}
		}
	}
	return out
}

// computeKey maps a quota resource name to the pod resource it counts and
// whether it counts requests or limits. ok is false for names that aren't
// about pod compute resources.
func computeKey(name string) (res string, limits bool, ok bool) {
	switch {
	case name == "cpu" || name == "memory" || name == "ephemeral-storage":
		return name, false, true
	case strings.HasPrefix(name, "requests.") && name != "requests.storage":
		return strings.TrimPrefix(name, "requests."), false, true
	case strings.HasPrefix(name, "limits."):
		return strings.TrimPrefix(name, "limits."), true, true
	}
	return "", false, false
}

// mustSpecify lists the quota resources a container has to set, by name,
// for quota admission to accept a pod.
var mustSpecify = map[string]bool{
	"cpu": true, "memory": true,
	"requests.cpu": true, "requests.memory": true,
	"limits.cpu": true, "limits.memory": true,
}

// quotaConstraint returns the "must specify" message for a pod, or "".
func quotaConstraint(pe PodEval, hard ResourceList) string {
	var parts []string
	for _, name := range sortedKeys(hard) {
		if !mustSpecify[name] {
			continue
		}
		res, limits, _ := computeKey(name)
		var missing []string
		for _, c := range pe.Containers {
			list := c.Req
			if limits {
				list = c.Lim
			}
			if _, ok := list[res]; !ok {
				missing = append(missing, c.Name)
			}
		}
		if len(missing) > 0 {
			sort.Strings(missing)
			parts = append(parts, fmt.Sprintf("%s for: %s", name, strings.Join(missing, ",")))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "must specify " + strings.Join(parts, "; ")
}

// podUsage returns what one pod adds to each resource of a quota.
func podUsage(pe PodEval, hard ResourceList) ResourceList {
	out := ResourceList{}
	for name := range hard {
		switch name {
		case "pods", "count/pods":
			out[name] = Q("1")
			continue
		}
		res, limits, ok := computeKey(name)
		if !ok {
			continue
		}
		list := pe.Req
		if limits {
			list = pe.Lim
		}
		if v, ok := list[res]; ok {
			out[name] = v
		}
	}
	return out
}
