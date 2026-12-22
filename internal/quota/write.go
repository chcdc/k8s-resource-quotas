package quota

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// WriteTable prints the report as an aligned table.
func WriteTable(out io.Writer, report Report) error {
	if _, err := fmt.Fprintf(out, "Name:       %s\nNamespace:  %s\n\n", report.Name, report.Namespace); err != nil {
		return err
	}

	// tabwriter buffers everything, so write errors surface in Flush.
	table := tabwriter.NewWriter(out, 0, 0, 3, ' ', 0)
	_, _ = fmt.Fprintln(table, "RESOURCE\tUSED\tHARD\tPERCENTAGE")
	for _, usage := range report.Usages {
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\n",
			usage.Resource,
			formatQuantity(usage.Resource, usage.Used),
			formatQuantity(usage.Resource, usage.Hard),
			FormatPercentage(usage),
		)
	}
	if err := table.Flush(); err != nil {
		return err
	}

	_, err := fmt.Fprintln(out)
	return err
}

// FormatPercentage returns the percentage for display, or "n/a" if there is none.
func FormatPercentage(usage Usage) string {
	percentage, ok := usage.Percentage()
	if !ok {
		return "n/a"
	}

	return fmt.Sprintf("%.1f%%", percentage)
}

// formatQuantity turns plain byte counts into binary units. Other resources
// keep their original form, since 2000000 pods is not 1.91Mi.
func formatQuantity(name corev1.ResourceName, quantity resource.Quantity) string {
	text := quantity.String()
	if !isByteResource(name) {
		return text
	}

	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return text // Already has a unit suffix.
	}

	units := []struct {
		suffix string
		size   int64
	}{
		{"Ti", 1 << 40},
		{"Gi", 1 << 30},
		{"Mi", 1 << 20},
		{"Ki", 1 << 10},
	}
	for _, unit := range units {
		if value >= unit.size {
			return fmt.Sprintf("%.2f%s", float64(value)/float64(unit.size), unit.suffix)
		}
	}

	return text
}

func isByteResource(name corev1.ResourceName) bool {
	text := string(name)
	if strings.HasPrefix(text, "count/") {
		return false
	}

	// Per storage class: <class>.storageclass.storage.k8s.io/requests.storage
	if strings.HasSuffix(text, ".storageclass.storage.k8s.io/requests.storage") {
		return true
	}

	text = strings.TrimPrefix(text, "requests.")
	text = strings.TrimPrefix(text, "limits.")

	switch corev1.ResourceName(text) {
	case corev1.ResourceMemory, corev1.ResourceStorage, corev1.ResourceEphemeralStorage:
		return true
	}

	return strings.HasPrefix(text, corev1.ResourceHugePagesPrefix)
}
