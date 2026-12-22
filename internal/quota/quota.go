// Package quota computes and prints ResourceQuota usage.
package quota

import (
	"slices"
	"sort"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// Report is the usage of a single ResourceQuota.
type Report struct {
	Name      string
	Namespace string
	Usages    []Usage
	// Pending lists the resources whose usage Kubernetes has not computed yet
	// for the current spec. Their usages are missing or outdated.
	Pending []corev1.ResourceName
}

// Usage compares what is used of a resource with its hard limit.
type Usage struct {
	Resource corev1.ResourceName
	Used     resource.Quantity
	Hard     resource.Quantity
}

// NewReport builds a Report with usages and pending resources sorted by name.
func NewReport(rq *corev1.ResourceQuota) Report {
	report := Report{
		Name:      rq.Name,
		Namespace: rq.Namespace,
		Usages:    make([]Usage, 0, len(rq.Status.Hard)),
	}

	for name, hard := range rq.Status.Hard {
		report.Usages = append(report.Usages, Usage{
			Resource: name,
			Used:     rq.Status.Used[name],
			Hard:     hard,
		})
	}

	sort.Slice(report.Usages, func(i, j int) bool {
		return report.Usages[i].Resource < report.Usages[j].Resource
	})

	for name, want := range rq.Spec.Hard {
		hard, hasHard := rq.Status.Hard[name]
		_, hasUsed := rq.Status.Used[name]
		if !hasHard || !hasUsed || hard.Cmp(want) != 0 {
			report.Pending = append(report.Pending, name)
		}
	}
	slices.Sort(report.Pending)

	return report
}

// Percentage returns how much of the hard limit is used. It returns false when
// the limit is zero and something is used, because no percentage exists.
func (u Usage) Percentage() (float64, bool) {
	if u.Hard.IsZero() {
		return 0, u.Used.IsZero()
	}

	return u.Used.AsApproximateFloat64() / u.Hard.AsApproximateFloat64() * 100, true
}

// Only returns a copy of the report limited to the given resource names.
func (r Report) Only(resources []string) Report {
	usages, pending := r.Usages, r.Pending
	r.Usages, r.Pending = nil, nil

	for _, usage := range usages {
		if slices.Contains(resources, string(usage.Resource)) {
			r.Usages = append(r.Usages, usage)
		}
	}
	for _, name := range pending {
		if slices.Contains(resources, string(name)) {
			r.Pending = append(r.Pending, name)
		}
	}

	return r
}
