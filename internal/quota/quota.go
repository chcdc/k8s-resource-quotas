// Package quota computes and prints ResourceQuota usage.
package quota

import (
	"sort"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// Report is the usage of a single ResourceQuota.
type Report struct {
	Name      string
	Namespace string
	Usages    []Usage
}

// Usage compares what is used of a resource with its hard limit.
type Usage struct {
	Resource corev1.ResourceName
	Used     resource.Quantity
	Hard     resource.Quantity
}

// NewReport builds a Report with usages sorted by resource name.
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
