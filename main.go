package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"

	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kubectl-resource-quota/internal/quota"
)

// version is set at build time through -ldflags "-X main.version=...".
var version = "dev"

const (
	outputTable = "table"
	outputJSON  = "json"

	exitError         = 1
	exitQuotaExceeded = 2
)

type options struct {
	namespaces    string
	allNamespaces bool
	kubeconfig    string
	kubeContext   string
	output        string
	failAbove     float64
}

// thresholdError means that every quota was read and at least one resource is
// above --fail-above.
type thresholdError struct {
	limit    float64
	exceeded []string
}

func (e *thresholdError) Error() string {
	return fmt.Sprintf("usage above %g%%:\n  %s", e.limit, strings.Join(e.exceeded, "\n  "))
}

func main() {
	if err := newRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(exitCode(err))
	}
}

// exitCode returns exitQuotaExceeded only for a plain thresholdError. Joined
// with a read failure the check is incomplete, so exitError wins.
func exitCode(err error) int {
	if _, ok := err.(*thresholdError); ok { //nolint:errorlint // joined errors must not match
		return exitQuotaExceeded
	}

	return exitError
}

func newRootCmd() *cobra.Command {
	var opts options

	cmd := &cobra.Command{
		Use:   "kubectl-resource_quota",
		Short: "View resource quotas for Kubernetes namespaces",
		Long: `A kubectl plugin that shows resource quota usage per namespace, with percentages.

Exit codes:
  0  all quotas were read and none is above --fail-above
  1  invalid usage, a namespace could not be read, or --fail-above
     found no quota in a namespace given in --namespaces, or a quota
     whose usage is not computed yet
  2  at least one resource is above --fail-above`,
		Example: `  kubectl resource-quota -n team-a,team-b
  kubectl resource-quota -A -o json
  kubectl resource-quota -n prod --fail-above 85`,
		Version: version,
		// kubectl splits plugin names on dashes, so the binary has an underscore
		// and kubectl accepts it as a dash.
		Annotations:   map[string]string{cobra.CommandDisplayNameAnnotation: "kubectl resource-quota"},
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if opts.output != outputTable && opts.output != outputJSON {
				return fmt.Errorf("invalid --output %q: use %s or %s", opts.output, outputTable, outputJSON)
			}

			checkThreshold := cmd.Flags().Changed("fail-above")
			if checkThreshold && (math.IsNaN(opts.failAbove) || opts.failAbove < 0) {
				return fmt.Errorf("invalid --fail-above %g: use a percentage of 0 or more", opts.failAbove)
			}

			namespaces := []string{metav1.NamespaceAll}
			if !opts.allNamespaces {
				var err error
				if namespaces, err = parseNamespaces(opts.namespaces); err != nil {
					return err
				}
			}

			lister, err := newLister(opts.kubeconfig, opts.kubeContext)
			if err != nil {
				return err
			}

			reports, empty, err := collect(cmd.Context(), lister, namespaces)
			if checkThreshold && !opts.allNamespaces {
				// The API returns an empty list for a namespace that does not
				// exist, so a typo would pass the check.
				for _, namespace := range empty {
					err = errors.Join(err, fmt.Errorf("no quota to check in %s", describeNamespace(namespace)))
				}
				empty = nil
			}
			pending := findPending(reports)
			if checkThreshold {
				for _, message := range pending {
					err = errors.Join(err, errors.New(message))
				}
				pending = nil
			}
			if writeErr := write(cmd.OutOrStdout(), cmd.ErrOrStderr(), opts.output, reports, empty, pending); writeErr != nil {
				return errors.Join(err, fmt.Errorf("writing output: %w", writeErr))
			}

			if checkThreshold {
				if exceeded := findExceeded(reports, opts.failAbove); len(exceeded) > 0 {
					thresholdErr := &thresholdError{limit: opts.failAbove, exceeded: exceeded}
					if err == nil {
						return thresholdErr
					}
					return errors.Join(err, thresholdErr)
				}
			}

			return err
		},
	}

	cmd.Flags().StringVarP(&opts.namespaces, "namespaces", "n", "", "Comma-separated namespaces to check: ns1,ns2,ns3")
	cmd.Flags().BoolVarP(&opts.allNamespaces, "all-namespaces", "A", false, "Check every namespace")
	cmd.Flags().StringVarP(&opts.output, "output", "o", outputTable, "Output format: table or json")
	cmd.Flags().Float64Var(&opts.failAbove, "fail-above", 0, "Exit with code 2 if any resource is above this percentage")
	cmd.Flags().StringVar(&opts.kubeconfig, "kubeconfig", "", "Path to the kubeconfig file (default: $KUBECONFIG, then ~/.kube/config)")
	cmd.Flags().StringVar(&opts.kubeContext, "context", "", "Kubeconfig context to use (default: current context)")
	cmd.MarkFlagsOneRequired("namespaces", "all-namespaces")
	cmd.MarkFlagsMutuallyExclusive("namespaces", "all-namespaces")

	return cmd
}

func parseNamespaces(value string) ([]string, error) {
	var namespaces []string
	for _, namespace := range strings.Split(value, ",") {
		if namespace = strings.TrimSpace(namespace); namespace != "" {
			namespaces = append(namespaces, namespace)
		}
	}

	if len(namespaces) == 0 {
		return nil, errors.New("no namespace given in --namespaces")
	}

	return namespaces, nil
}

// collect reads the quotas of every namespace and also returns the namespaces
// without any. A failing namespace does not stop the others; all failures are
// returned together, next to the reports that could be read.
func collect(ctx context.Context, lister quotaLister, namespaces []string) ([]quota.Report, []string, error) {
	var (
		reports []quota.Report
		empty   []string
		errs    []error
	)

	for _, namespace := range namespaces {
		items, err := lister.ListQuotas(ctx, namespace)
		if err != nil {
			errs = append(errs, fmt.Errorf("listing quotas in %s: %w", describeNamespace(namespace), err))
			continue
		}

		if len(items) == 0 {
			empty = append(empty, namespace)
		}
		for i := range items {
			reports = append(reports, quota.NewReport(&items[i]))
		}
	}

	return reports, empty, errors.Join(errs...)
}

// write prints the reports to out. Notices about empty namespaces and pending
// quotas go to errOut, so that JSON on stdout stays valid.
func write(out, errOut io.Writer, format string, reports []quota.Report, empty, pending []string) error {
	if format == outputJSON {
		if err := quota.WriteJSON(out, reports); err != nil {
			return err
		}
	} else {
		for _, report := range reports {
			if err := quota.WriteTable(out, report); err != nil {
				return err
			}
		}
	}

	for _, namespace := range empty {
		if _, err := fmt.Fprintf(errOut, "No quotas found in %s\n", describeNamespace(namespace)); err != nil {
			return err
		}
	}
	for _, message := range pending {
		if _, err := fmt.Fprintln(errOut, message); err != nil {
			return err
		}
	}

	return nil
}

// findPending describes every quota whose usage is not computed yet. The quota
// controller fills it in shortly after a quota is created or changed.
func findPending(reports []quota.Report) []string {
	var pending []string
	for _, report := range reports {
		if len(report.Pending) == 0 {
			continue
		}

		names := make([]string, 0, len(report.Pending))
		for _, name := range report.Pending {
			names = append(names, string(name))
		}
		pending = append(pending, fmt.Sprintf("quota %s/%s: usage not computed yet for %s",
			report.Namespace, report.Name, strings.Join(names, ", ")))
	}

	return pending
}

// findExceeded describes every usage above the limit. Using a resource whose
// hard limit is zero always counts as above.
func findExceeded(reports []quota.Report, limit float64) []string {
	var exceeded []string
	for _, report := range reports {
		for _, usage := range report.Usages {
			percentage, ok := usage.Percentage()
			if ok && percentage <= limit {
				continue
			}

			exceeded = append(exceeded, fmt.Sprintf("%s/%s %s: %s",
				report.Namespace, report.Name, usage.Resource, quota.FormatPercentage(usage)))
		}
	}

	return exceeded
}

func describeNamespace(namespace string) string {
	if namespace == metav1.NamespaceAll {
		return "any namespace"
	}

	return fmt.Sprintf("namespace %q", namespace)
}
