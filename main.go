package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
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
	resources     string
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
     could not check everything it was asked to
  2  at least one resource is above --fail-above`,
		Example: `  kubectl resource-quota -n team-a,team-b
  kubectl resource-quota -A -o json
  kubectl resource-quota -n prod --fail-above 85
  kubectl resource-quota -n prod --fail-above 85 --resources limits.memory,requests.cpu`,
		Version: version,
		// kubectl splits plugin names on dashes, so the binary has an underscore
		// and kubectl accepts it as a dash.
		Annotations:   map[string]string{cobra.CommandDisplayNameAnnotation: "kubectl resource-quota"},
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return execute(cmd, opts)
		},
	}

	cmd.Flags().StringVarP(&opts.namespaces, "namespaces", "n", "", "Comma-separated namespaces to check: ns1,ns2,ns3 (default: namespace of the context)")
	cmd.Flags().BoolVarP(&opts.allNamespaces, "all-namespaces", "A", false, "Check every namespace")
	cmd.Flags().StringVar(&opts.resources, "resources", "", "Comma-separated resources to show and check, as named in the quota (default: all)")
	cmd.Flags().StringVarP(&opts.output, "output", "o", outputTable, "Output format: table or json")
	cmd.Flags().Float64Var(&opts.failAbove, "fail-above", 0, "Exit with code 2 if any resource is above this percentage")
	cmd.Flags().StringVar(&opts.kubeconfig, "kubeconfig", "", "Path to the kubeconfig file (default: $KUBECONFIG, then ~/.kube/config)")
	cmd.Flags().StringVar(&opts.kubeContext, "context", "", "Kubeconfig context to use (default: current context)")
	cmd.MarkFlagsMutuallyExclusive("namespaces", "all-namespaces")

	return cmd
}

func execute(cmd *cobra.Command, opts options) error {
	if opts.output != outputTable && opts.output != outputJSON {
		return fmt.Errorf("invalid --output %q: use %s or %s", opts.output, outputTable, outputJSON)
	}

	checkThreshold := cmd.Flags().Changed("fail-above")
	if checkThreshold && (math.IsNaN(opts.failAbove) || opts.failAbove < 0) {
		return fmt.Errorf("invalid --fail-above %g: use a percentage of 0 or more", opts.failAbove)
	}

	var namespaces, resources []string
	var err error
	if cmd.Flags().Changed("resources") {
		if resources, err = parseList("resources", opts.resources); err != nil {
			return err
		}
	}

	useContextNamespace := false
	switch {
	case opts.allNamespaces:
		namespaces = []string{metav1.NamespaceAll}
	case cmd.Flags().Changed("namespaces"):
		if namespaces, err = parseList("namespaces", opts.namespaces); err != nil {
			return err
		}
	case checkThreshold:
		// The context may point to another namespace on a CI runner, and the
		// check would pass without looking at the intended one.
		return errors.New("--fail-above needs --namespaces or --all-namespaces")
	default:
		useContextNamespace = true
	}

	lister, contextNamespace, err := newLister(opts.kubeconfig, opts.kubeContext)
	if err != nil {
		return err
	}
	if useContextNamespace {
		namespaces = []string{contextNamespace}
	}

	reports, empty, err := collect(cmd.Context(), lister, namespaces)

	var notices, unchecked []string
	for _, namespace := range empty {
		message := "no quotas found in " + describeNamespace(namespace)
		if opts.allNamespaces {
			notices = append(notices, message)
		} else {
			// The API returns an empty list for a namespace that does not
			// exist, so a typo would pass the check.
			unchecked = append(unchecked, message)
		}
	}
	if len(resources) > 0 {
		var unmatched []string
		reports, unmatched = selectResources(reports, resources, !opts.allNamespaces)
		unchecked = append(unchecked, unmatched...)
	}
	unchecked = append(unchecked, findPending(reports)...)

	if checkThreshold {
		for _, message := range unchecked {
			err = errors.Join(err, errors.New(message))
		}
	} else {
		notices = append(notices, unchecked...)
	}

	if writeErr := write(cmd.OutOrStdout(), cmd.ErrOrStderr(), opts.output, reports, notices); writeErr != nil {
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
}

func parseList(flag, value string) ([]string, error) {
	var items []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}

	if len(items) == 0 {
		return nil, fmt.Errorf("--%s is empty", flag)
	}

	return items, nil
}

// selectResources keeps only the given resources and drops the quotas left
// without any. It also describes what matched nothing: resources missing from
// every quota and, if perNamespace is set, namespaces without any of them.
func selectResources(reports []quota.Report, resources []string, perNamespace bool) ([]quota.Report, []string) {
	var (
		selected   []quota.Report
		namespaces []string
		unmatched  []string
		found      = map[string]bool{}
		covered    = map[string]bool{}
	)

	for _, report := range reports {
		if !slices.Contains(namespaces, report.Namespace) {
			namespaces = append(namespaces, report.Namespace)
		}

		report = report.Only(resources)
		for _, usage := range report.Usages {
			found[string(usage.Resource)] = true
		}
		for _, name := range report.Pending {
			found[string(name)] = true
		}
		if len(report.Usages)+len(report.Pending) > 0 {
			covered[report.Namespace] = true
			selected = append(selected, report)
		}
	}

	for _, name := range resources {
		if !found[name] {
			unmatched = append(unmatched, fmt.Sprintf("resource %q is not in any of the quotas read", name))
		}
	}
	for _, namespace := range namespaces {
		if perNamespace && !covered[namespace] {
			unmatched = append(unmatched, fmt.Sprintf("no quota in namespace %q has the resources given in --resources", namespace))
		}
	}

	return selected, unmatched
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

// write prints the reports to out. Notices go to errOut, so that JSON on stdout
// stays valid.
func write(out, errOut io.Writer, format string, reports []quota.Report, notices []string) error {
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

	for _, notice := range notices {
		if _, err := fmt.Fprintln(errOut, "Notice:", notice); err != nil {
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
