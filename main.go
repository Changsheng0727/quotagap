// Command quotagap reads rendered Kubernetes manifests together with the
// namespace's ResourceQuota and LimitRange objects and reports pods that
// admission will refuse, quotas the workloads don't fit in, rolling updates
// that can't get a surge pod, autoscalers the quota stops early, and Jobs or
// hooks with no room next to the running workloads. It never contacts a
// cluster.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
)

const version = "0.1.0"

// Exit codes are part of the interface.
const (
	exitOK        = 0
	exitFindings  = 1
	exitUsage     = 2
	exitUntrusted = 3
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("quotagap", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var opt Options
	fs.StringVar(&opt.Namespace, "n", "", "namespace for objects that don't set one (default: the namespace of the ResourceQuota and LimitRange objects, if they share one)")
	fs.StringVar(&opt.Used, "used", "", "what to do with status.used in ResourceQuota objects from a cluster: `new` (the manifests aren't running yet, add them), running (they already run and are counted in status.used) or ignore")
	fs.IntVar(&opt.Nodes, "nodes", 0, "number of nodes DaemonSets run on")
	failFlag := fs.Bool("fail", false, "exit 1 when there are findings")
	jsonFlag := fs.Bool("json", false, "print JSON")
	showVersion := fs.Bool("version", false, "print the version")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: quotagap [-n NAMESPACE] [-used new|running|ignore] [-nodes N] [-fail] [-json] FILE|DIR|- ...")
		fmt.Fprintln(stderr, "\nGive the rendered manifests (helm template, kustomize build, kubectl get -o yaml) and the namespace's")
		fmt.Fprintln(stderr, "ResourceQuota and LimitRange objects. Exit codes: 0 done, 1 findings with -fail, 2 usage, 3 input can't be trusted.")
		fmt.Fprintln(stderr)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *showVersion {
		fmt.Fprintln(stdout, "quotagap", version)
		return exitOK
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return exitUsage
	}
	switch opt.Used {
	case "", "new", "running", "ignore":
	default:
		fmt.Fprintf(stderr, "quotagap: -used must be new, running or ignore, not %q\n", opt.Used)
		return exitUsage
	}
	if opt.Nodes < 0 {
		fmt.Fprintln(stderr, "quotagap: -nodes can't be negative")
		return exitUsage
	}

	in := load(fs.Args(), stdin)
	var res *Result
	if len(in.Untrusted) == 0 {
		res = check(in.Objects, opt)
	} else {
		res = &Result{Untrusted: in.Untrusted}
	}
	if len(res.Untrusted) > 0 {
		if *jsonFlag {
			writeJSON(stdout, jsonReport{Version: version, Untrusted: res.Untrusted})
		} else {
			fmt.Fprintf(stdout, "quotagap: can't check this input. No result:\n")
			for _, u := range res.Untrusted {
				fmt.Fprintf(stdout, "  %s\n", u)
			}
		}
		return exitUntrusted
	}
	if res.HasUsed && opt.Used == "" {
		fmt.Fprintln(stderr, "quotagap: a ResourceQuota has status.used, so it came from a cluster. Say what it means:")
		fmt.Fprintln(stderr, "  -used running  the workloads in the manifests already run and are counted in status.used (an upgrade)")
		fmt.Fprintln(stderr, "  -used new      they aren't running yet, so add them to status.used (a first install)")
		fmt.Fprintln(stderr, "  -used ignore   check the manifests alone, as if the namespace held nothing else")
		return exitUsage
	}

	findings := 0
	for _, ns := range res.Namespaces {
		findings += len(ns.Findings)
	}
	if *jsonFlag {
		writeJSON(stdout, buildJSON(res))
	} else {
		writeText(stdout, res, opt)
	}
	if *failFlag && findings > 0 {
		return exitFindings
	}
	return exitOK
}

func writeJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}
