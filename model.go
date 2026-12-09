package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// The structs below hold only the fields quotagap reads. Field names follow
// the Kubernetes API.

type Meta struct {
	Name        string            `yaml:"name" json:"name"`
	Namespace   string            `yaml:"namespace" json:"namespace,omitempty"`
	Annotations map[string]string `yaml:"annotations" json:"-"`
}

type Resources struct {
	Requests ResourceList `yaml:"requests"`
	Limits   ResourceList `yaml:"limits"`
}

type Container struct {
	Name          string    `yaml:"name"`
	Image         string    `yaml:"image"`
	Resources     Resources `yaml:"resources"`
	RestartPolicy string    `yaml:"restartPolicy"`
}

type PodSpec struct {
	Containers            []Container  `yaml:"containers"`
	InitContainers        []Container  `yaml:"initContainers"`
	ActiveDeadlineSeconds *int64       `yaml:"activeDeadlineSeconds"`
	PriorityClassName     string       `yaml:"priorityClassName"`
	RuntimeClassName      string       `yaml:"runtimeClassName"`
	Overhead              ResourceList `yaml:"overhead"`
	Resources             *Resources   `yaml:"resources"`
}

type PodTemplate struct {
	Metadata Meta    `yaml:"metadata"`
	Spec     PodSpec `yaml:"spec"`
}

// IntOrString is an int or a percentage such as "25%".
type IntOrString struct {
	set   bool
	isPct bool
	n     int
}

func (v *IntOrString) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.ScalarNode {
		return fmt.Errorf("line %d: expected a number or a percentage", n.Line)
	}
	s := strings.TrimSpace(n.Value)
	if strings.HasSuffix(s, "%") {
		i, err := strconv.Atoi(strings.TrimSuffix(s, "%"))
		if err != nil || i < 0 {
			return fmt.Errorf("line %d: %q is not a valid percentage", n.Line, s)
		}
		*v = IntOrString{set: true, isPct: true, n: i}
		return nil
	}
	i, err := strconv.Atoi(s)
	if err != nil || i < 0 {
		return fmt.Errorf("line %d: %q is not a valid number or percentage", n.Line, s)
	}
	*v = IntOrString{set: true, n: i}
	return nil
}

// scaled resolves the value against total, rounding up or down the way the
// Deployment controller does (surge up, unavailable down).
func (v IntOrString) scaled(total int, def string, roundUp bool) int {
	if !v.set {
		var d IntOrString
		_ = d.UnmarshalYAML(&yaml.Node{Kind: yaml.ScalarNode, Value: def})
		v = d
	}
	if !v.isPct {
		return v.n
	}
	f := float64(v.n) * float64(total) / 100
	if roundUp {
		return int(math.Ceil(f))
	}
	return int(math.Floor(f))
}

type RollingUpdate struct {
	MaxSurge       IntOrString `yaml:"maxSurge"`
	MaxUnavailable IntOrString `yaml:"maxUnavailable"`
}

type Strategy struct {
	Type          string         `yaml:"type"`
	RollingUpdate *RollingUpdate `yaml:"rollingUpdate"`
}

type PVCSpec struct {
	StorageClassName *string   `yaml:"storageClassName"`
	Resources        Resources `yaml:"resources"`
}

type PVCTemplate struct {
	Metadata Meta    `yaml:"metadata"`
	Spec     PVCSpec `yaml:"spec"`
}

type WorkloadSpec struct {
	Replicas             *int          `yaml:"replicas"`
	Parallelism          *int          `yaml:"parallelism"`
	Completions          *int          `yaml:"completions"`
	Template             *PodTemplate  `yaml:"template"`
	Strategy             Strategy      `yaml:"strategy"`
	UpdateStrategy       Strategy      `yaml:"updateStrategy"`
	VolumeClaimTemplates []PVCTemplate `yaml:"volumeClaimTemplates"`
	JobTemplate          *struct {
		Spec WorkloadSpec `yaml:"spec"`
	} `yaml:"jobTemplate"`
	ConcurrencyPolicy string `yaml:"concurrencyPolicy"`
}

type HPASpec struct {
	ScaleTargetRef struct {
		Kind string `yaml:"kind"`
		Name string `yaml:"name"`
	} `yaml:"scaleTargetRef"`
	MinReplicas *int `yaml:"minReplicas"`
	MaxReplicas int  `yaml:"maxReplicas"`
}

type LimitRangeItem struct {
	Type                 string       `yaml:"type"`
	Max                  ResourceList `yaml:"max"`
	Min                  ResourceList `yaml:"min"`
	Default              ResourceList `yaml:"default"`
	DefaultRequest       ResourceList `yaml:"defaultRequest"`
	MaxLimitRequestRatio ResourceList `yaml:"maxLimitRequestRatio"`
}

type LimitRangeSpec struct {
	Limits []LimitRangeItem `yaml:"limits"`
}

type ScopeExpr struct {
	ScopeName string   `yaml:"scopeName"`
	Operator  string   `yaml:"operator"`
	Values    []string `yaml:"values"`
}

type QuotaSpec struct {
	Hard          ResourceList `yaml:"hard"`
	Scopes        []string     `yaml:"scopes"`
	ScopeSelector *struct {
		MatchExpressions []ScopeExpr `yaml:"matchExpressions"`
	} `yaml:"scopeSelector"`
}

type QuotaStatus struct {
	Hard ResourceList `yaml:"hard"`
	Used ResourceList `yaml:"used"`
}

type ServiceSpec struct {
	Type      string `yaml:"type"`
	ClusterIP string `yaml:"clusterIP"`
	Ports     []struct {
		NodePort int `yaml:"nodePort"`
	} `yaml:"ports"`
}

// Object is one Kubernetes object read from a file.
type Object struct {
	APIVersion string    `yaml:"apiVersion"`
	Kind       string    `yaml:"kind"`
	Metadata   Meta      `yaml:"metadata"`
	Spec       yaml.Node `yaml:"spec"`
	Status     yaml.Node `yaml:"status"`
	Items      []yaml.Node
	File       string
	Line       int
}

func (o *Object) Ref() string { return o.Kind + "/" + o.Metadata.Name }
func (o *Object) Pos() string { return fmt.Sprintf("%s:%d", o.File, o.Line) }

func (o *Object) group() string {
	if i := strings.Index(o.APIVersion, "/"); i >= 0 {
		return o.APIVersion[:i]
	}
	return ""
}

// kinds quotagap knows, with the resource name ResourceQuota uses in
// count/<resource> and whether the object lives in a namespace.
var knownKinds = map[string]struct {
	resource   string
	namespaced bool
}{
	"Pod":                            {"pods", true},
	"Deployment":                     {"deployments.apps", true},
	"StatefulSet":                    {"statefulsets.apps", true},
	"DaemonSet":                      {"daemonsets.apps", true},
	"ReplicaSet":                     {"replicasets.apps", true},
	"ReplicationController":          {"replicationcontrollers", true},
	"Job":                            {"jobs.batch", true},
	"CronJob":                        {"cronjobs.batch", true},
	"Service":                        {"services", true},
	"ConfigMap":                      {"configmaps", true},
	"Secret":                         {"secrets", true},
	"PersistentVolumeClaim":          {"persistentvolumeclaims", true},
	"ServiceAccount":                 {"serviceaccounts", true},
	"ResourceQuota":                  {"resourcequotas", true},
	"LimitRange":                     {"limitranges", true},
	"HorizontalPodAutoscaler":        {"horizontalpodautoscalers.autoscaling", true},
	"PodDisruptionBudget":            {"poddisruptionbudgets.policy", true},
	"Ingress":                        {"ingresses.networking.k8s.io", true},
	"NetworkPolicy":                  {"networkpolicies.networking.k8s.io", true},
	"Role":                           {"roles.rbac.authorization.k8s.io", true},
	"RoleBinding":                    {"rolebindings.rbac.authorization.k8s.io", true},
	"Endpoints":                      {"endpoints", true},
	"Event":                          {"events", true},
	"Lease":                          {"leases.coordination.k8s.io", true},
	"Namespace":                      {"namespaces", false},
	"ClusterRole":                    {"clusterroles.rbac.authorization.k8s.io", false},
	"ClusterRoleBinding":             {"clusterrolebindings.rbac.authorization.k8s.io", false},
	"CustomResourceDefinition":       {"customresourcedefinitions.apiextensions.k8s.io", false},
	"StorageClass":                   {"storageclasses.storage.k8s.io", false},
	"PriorityClass":                  {"priorityclasses.scheduling.k8s.io", false},
	"PersistentVolume":               {"persistentvolumes", false},
	"ValidatingWebhookConfiguration": {"validatingwebhookconfigurations.admissionregistration.k8s.io", false},
	"MutatingWebhookConfiguration":   {"mutatingwebhookconfigurations.admissionregistration.k8s.io", false},
	"APIService":                     {"apiservices.apiregistration.k8s.io", false},
	"IngressClass":                   {"ingressclasses.networking.k8s.io", false},
	"RuntimeClass":                   {"runtimeclasses.node.k8s.io", false},
}

// builtinGroups lists the API groups that the kinds above belong to, so a
// custom resource that happens to share a kind name (an Argo "Rollout" is not
// one, but a CRD named "Job" in another group could be) is not mistaken for
// a built-in one.
var builtinGroups = map[string]bool{
	"": true, "apps": true, "batch": true, "autoscaling": true, "policy": true,
	"networking.k8s.io": true, "rbac.authorization.k8s.io": true, "coordination.k8s.io": true,
	"apiextensions.k8s.io": true, "storage.k8s.io": true, "scheduling.k8s.io": true,
	"admissionregistration.k8s.io": true, "apiregistration.k8s.io": true, "node.k8s.io": true,
	"events.k8s.io": true, "extensions": true,
}

func (o *Object) builtin() bool {
	_, ok := knownKinds[o.Kind]
	return ok && builtinGroups[o.group()]
}
