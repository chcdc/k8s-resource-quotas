package quota

import (
	"encoding/json"
	"io"
)

type jsonOutput struct {
	Quotas []jsonReport `json:"quotas"`
}

type jsonReport struct {
	Name      string      `json:"name"`
	Namespace string      `json:"namespace"`
	Usages    []jsonUsage `json:"usages"`
}

type jsonUsage struct {
	Resource string `json:"resource"`
	Used     string `json:"used"`
	Hard     string `json:"hard"`
	// Percentage is null when the hard limit is zero and something is used.
	Percentage *float64 `json:"percentage"`
}

// WriteJSON prints the reports as one JSON document. Quantities keep the
// Kubernetes notation, without the rounding applied to the table.
func WriteJSON(out io.Writer, reports []Report) error {
	output := jsonOutput{Quotas: make([]jsonReport, 0, len(reports))}
	for _, report := range reports {
		usages := make([]jsonUsage, 0, len(report.Usages))
		for _, usage := range report.Usages {
			item := jsonUsage{
				Resource: string(usage.Resource),
				Used:     usage.Used.String(),
				Hard:     usage.Hard.String(),
			}
			if percentage, ok := usage.Percentage(); ok {
				item.Percentage = &percentage
			}
			usages = append(usages, item)
		}

		output.Quotas = append(output.Quotas, jsonReport{
			Name:      report.Name,
			Namespace: report.Namespace,
			Usages:    usages,
		})
	}

	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(output)
}
