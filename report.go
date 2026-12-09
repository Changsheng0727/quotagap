package main

import (
	"fmt"
	"io"
	"sort"
	"strings"
)

type jsonQuota struct {
	Name   string            `json:"name"`
	File   string            `json:"file"`
	Line   int               `json:"line"`
	Hard   map[string]string `json:"hard"`
	Base   map[string]string `json:"base,omitempty"`
	Steady map[string]string `json:"steady"`
}

type jsonWorkload struct {
	Object         string            `json:"object"`
	File           string            `json:"file"`
	Line           int               `json:"line"`
	Pods           int               `json:"pods"`
	Surge          int               `json:"surge,omitempty"`
	MaxUnavailable int               `json:"maxUnavailable,omitempty"`
	HPAMax         int               `json:"hpaMaxReplicas,omitempty"`
	Transient      string            `json:"transient,omitempty"`
	PodRequests    map[string]string `json:"podRequests"`
	PodLimits      map[string]string `json:"podLimits"`
	SurgeRoom      int               `json:"surgeRoom"`
	ScaleRoom      int               `json:"scaleRoom"`
	Room           int               `json:"room"`
	Defaulted      []string          `json:"defaulted,omitempty"`
	Rejected       []string          `json:"rejected,omitempty"`
}

type jsonNamespace struct {
	Namespace   string         `json:"namespace"`
	Quotas      []jsonQuota    `json:"quotas"`
	LimitRanges []string       `json:"limitRanges"`
	Workloads   []jsonWorkload `json:"workloads"`
	Notes       []string       `json:"notes,omitempty"`
}

type jsonReport struct {
	Version          string          `json:"version"`
	DefaultNamespace string          `json:"defaultNamespace,omitempty"`
	Namespaces       []jsonNamespace `json:"namespaces,omitempty"`
	Findings         []Finding       `json:"findings"`
	Ignored          map[string]int  `json:"ignoredKinds,omitempty"`
	Unchecked        []string        `json:"notChecked,omitempty"`
	Untrusted        []string        `json:"untrusted,omitempty"`
}

func strMap(r ResourceList) map[string]string {
	out := map[string]string{}
	for k, v := range r {
		out[k] = v.String()
	}
	return out
}

func buildJSON(res *Result) jsonReport {
	rep := jsonReport{Version: version, DefaultNamespace: res.DefaultNS, Findings: []Finding{}, Ignored: res.Ignored, Unchecked: res.Unchecked}
	for _, ns := range res.Namespaces {
		jn := jsonNamespace{Namespace: ns.Namespace, Quotas: []jsonQuota{}, LimitRanges: []string{}, Workloads: []jsonWorkload{}, Notes: ns.Notes}
		for _, qr := range ns.Quotas {
			o := qr.Quota.Obj
			jq := jsonQuota{Name: o.Metadata.Name, File: o.File, Line: o.Line, Hard: strMap(qr.Quota.Hard), Steady: strMap(qr.Steady)}
			if len(qr.Base) > 0 {
				jq.Base = strMap(qr.Base)
			}
			jn.Quotas = append(jn.Quotas, jq)
		}
		for _, lr := range ns.LimitRanges {
			jn.LimitRanges = append(jn.LimitRanges, lr.Obj.Metadata.Name)
		}
		for _, w := range ns.Workloads {
			jn.Workloads = append(jn.Workloads, jsonWorkload{
				Object: w.Obj.Ref(), File: w.Obj.File, Line: w.Obj.Line, Pods: w.Steady,
				Surge: w.Surge, MaxUnavailable: w.MaxUnavailable, HPAMax: w.HPAMax, Transient: w.Transient,
				PodRequests: strMap(w.Eval.Req), PodLimits: strMap(w.Eval.Lim),
				SurgeRoom: w.SurgeRoom, ScaleRoom: w.ScaleRoom, Room: w.Room,
				Defaulted: w.Eval.Defaulted, Rejected: w.Rejected,
			})
		}
		rep.Namespaces = append(rep.Namespaces, jn)
		rep.Findings = append(rep.Findings, ns.Findings...)
	}
	return rep
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// wrap breaks s into lines of at most width characters after indent.
func wrap(s string, indent string, width int) string {
	var b strings.Builder
	line := indent
	for _, word := range strings.Fields(s) {
		if len(line) > len(indent) && len(line)+1+len(word) > width {
			b.WriteString(line + "\n")
			line = indent
		}
		if len(line) > len(indent) {
			line += " "
		}
		line += word
	}
	b.WriteString(line + "\n")
	return b.String()
}

func writeText(w io.Writer, res *Result, opt Options) {
	for i, ns := range res.Namespaces {
		if i > 0 {
			fmt.Fprintln(w)
		}
		pods, running, transient := 0, 0, 0
		for _, wl := range ns.Workloads {
			if wl.Transient == "" {
				pods += wl.Steady
				running++
			} else {
				transient++
			}
		}
		head := fmt.Sprintf("quotagap: namespace %s: %s, %s, %s with %s",
			ns.Namespace,
			plural(len(ns.Quotas), "ResourceQuota", "ResourceQuotas"),
			plural(len(ns.LimitRanges), "LimitRange", "LimitRanges"),
			plural(running, "workload", "workloads"),
			plural(pods, "pod", "pods"))
		if transient > 0 {
			head += fmt.Sprintf(", %s", plural(transient, "Job, CronJob or hook", "Jobs, CronJobs or hooks"))
		}
		head += "."
		switch len(ns.Findings) {
		case 0:
			head += " No problems found."
		default:
			head += " " + plural(len(ns.Findings), "problem.", "problems.")
		}
		fmt.Fprint(w, wrap(head, "", 80))
		if i == 0 && res.DefaultNS == ns.Namespace && res.DefaultNSFrom != "-n" {
			fmt.Fprint(w, wrap(fmt.Sprintf("Objects without a namespace are checked in %s (from %s; -n changes it).", res.DefaultNS, res.DefaultNSFrom), "", 80))
		}
		switch opt.Used {
		case "running":
			fmt.Fprint(w, wrap("Using status.used as the current usage, with the workloads already running (-used running).", "", 80))
		case "new":
			fmt.Fprint(w, wrap("Adding the workloads to status.used (-used new).", "", 80))
		}
		for _, f := range ns.Findings {
			fmt.Fprintf(w, "\n%-9s %s:%d  %s\n", f.Kind, f.File, f.Line, f.Object)
			fmt.Fprint(w, wrap(f.Message, "  ", 80))
			for _, d := range f.Details {
				fmt.Fprint(w, wrap(d, "    ", 80))
			}
		}
		for _, qr := range ns.Quotas {
			o := qr.Quota.Obj
			fmt.Fprintf(w, "\nResourceQuota %s (%s:%d)", o.Metadata.Name, o.File, o.Line)
			if len(qr.Quota.exprs) > 0 {
				var s []string
				for _, e := range qr.Quota.exprs {
					if e.ScopeName == "PriorityClass" {
						s = append(s, fmt.Sprintf("PriorityClass %s %s", e.Operator, strings.Join(e.Values, ",")))
					} else {
						s = append(s, e.ScopeName)
					}
				}
				fmt.Fprintf(w, ", scopes: %s", strings.Join(s, "; "))
			}
			fmt.Fprintln(w)
			rows := [][]string{{"resource", "hard", "steady", "free"}}
			if len(qr.Base) > 0 {
				rows[0] = []string{"resource", "hard", "used before", "steady", "free"}
			}
			for _, k := range sortedKeys(qr.Quota.Hard) {
				h := qr.Quota.Hard[k]
				s := qr.Steady[k]
				free := h.Sub(s)
				fs := free.String()
				if free.Sign() < 0 {
					fs = "over by " + s.Sub(h).String()
				}
				row := []string{k, h.String(), s.String(), fs}
				if len(qr.Base) > 0 {
					row = []string{k, h.String(), qr.Base[k].String(), s.String(), fs}
				}
				rows = append(rows, row)
			}
			writeTable(w, rows)
		}
		notes := append([]string{}, ns.Notes...)
		sort.Strings(notes)
		for _, n := range notes {
			fmt.Fprint(w, wrap("NOTE "+n, "", 80))
		}
	}
	for _, u := range res.Unchecked {
		fmt.Fprint(w, wrap("Not checked: "+u+".", "", 80))
	}
	if len(res.Ignored) > 0 {
		var kinds []string
		for k, n := range res.Ignored {
			kinds = append(kinds, fmt.Sprintf("%s (%d)", k, n))
		}
		sort.Strings(kinds)
		fmt.Fprint(w, wrap("Not counted: "+strings.Join(kinds, ", ")+".", "", 80))
	}
}

func writeTable(w io.Writer, rows [][]string) {
	widths := make([]int, len(rows[0]))
	for _, r := range rows {
		for i, c := range r {
			if len(c) > widths[i] {
				widths[i] = len(c)
			}
		}
	}
	for _, r := range rows {
		line := " "
		for i, c := range r {
			line += " " + c + strings.Repeat(" ", widths[i]-len(c))
		}
		fmt.Fprintln(w, strings.TrimRight(line, " "))
	}
}
