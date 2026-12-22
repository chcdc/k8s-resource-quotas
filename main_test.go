package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kubectl-resource-quota/internal/quota"
)

func TestParseList(t *testing.T) {
	got, err := parseList("namespaces", " a, b,,c ")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a", "b", "c"}; !slices.Equal(got, want) {
		t.Errorf("parseList() = %v, want %v", got, want)
	}

	if _, err := parseList("namespaces", " , "); err == nil {
		t.Error("parseList() accepted a list without items")
	}
}

type listerFunc func(namespace string) ([]corev1.ResourceQuota, error)

func (f listerFunc) ListQuotas(_ context.Context, namespace string) ([]corev1.ResourceQuota, error) {
	return f(namespace)
}

func TestCollectReportsFailuresAndContinues(t *testing.T) {
	forbidden := errors.New("forbidden")
	lister := listerFunc(func(namespace string) ([]corev1.ResourceQuota, error) {
		switch namespace {
		case "bad":
			return nil, forbidden
		case "good":
			return []corev1.ResourceQuota{{ObjectMeta: metav1.ObjectMeta{Name: "compute", Namespace: "good"}}}, nil
		}
		return nil, nil
	})

	reports, empty, err := collect(context.Background(), lister, []string{"bad", "good", "empty"})

	if !errors.Is(err, forbidden) || !strings.Contains(err.Error(), `"bad"`) {
		t.Errorf("collect() error = %v, want forbidden for namespace bad", err)
	}
	if len(reports) != 1 || reports[0].Name != "compute" {
		t.Errorf("collect() reports = %v, want only compute", reports)
	}
	if !slices.Equal(empty, []string{"empty"}) {
		t.Errorf("collect() empty = %v, want [empty]", empty)
	}
}

// writeKubeconfig creates a kubeconfig whose current context points to a closed
// port, and whose "live" context points to server.
func writeKubeconfig(t *testing.T, server string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config")
	content := `apiVersion: v1
kind: Config
clusters:
- {name: live, cluster: {server: "` + server + `"}}
- {name: dead, cluster: {server: "http://127.0.0.1:1"}}
users:
- {name: user, user: {}}
contexts:
- {name: live, context: {cluster: live, user: user, namespace: a}}
- {name: dead, context: {cluster: dead, user: user}}
current-context: dead
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestCommandSelectsKubeconfigAndContext(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"kind":"ResourceQuotaList","apiVersion":"v1","items":[]}`))
	}))
	defer server.Close()
	path := writeKubeconfig(t, server.URL)

	tests := []struct {
		name    string
		env     string
		args    []string
		wantErr bool
	}{
		{"KUBECONFIG with context", path, []string{"-n", "a", "--context", "live"}, false},
		{"flag wins over KUBECONFIG", "/does/not/exist", []string{"-n", "a", "--context", "live", "--kubeconfig", path}, false},
		{"API unreachable", path, []string{"-n", "a"}, true},
		{"unknown context", path, []string{"-n", "a", "--context", "missing"}, true},
		{"namespace of the context", path, []string{"--context", "live"}, false},
		{"empty namespaces", path, []string{"-n", "", "--context", "live"}, true},
		{"empty resources", path, []string{"--resources", ",", "--context", "live"}, true},
		{"namespaces with all-namespaces", path, []string{"-n", "a", "-A", "--context", "live"}, true},
		{"invalid output", path, []string{"-A", "-o", "yaml", "--context", "live"}, true},
		{"negative threshold", path, []string{"-A", "--fail-above=-1", "--context", "live"}, true},
		{"NaN threshold", path, []string{"-A", "--fail-above", "NaN", "--context", "live"}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("KUBECONFIG", tt.env)
			cmd := newRootCmd()
			// A nil slice would make cobra read os.Args.
			cmd.SetArgs(append([]string{}, tt.args...))
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})

			if err := cmd.Execute(); (err != nil) != tt.wantErr {
				t.Errorf("Execute() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestCommandOutputAndExitCodes(t *testing.T) {
	const item = `{"metadata":{"name":"q","namespace":"a"},"status":{"hard":{"pods":"10"},"used":{"pods":"9"}}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		items := ""
		switch r.URL.Path {
		case "/api/v1/resourcequotas", "/api/v1/namespaces/a/resourcequotas":
			items = item
		case "/api/v1/namespaces/new/resourcequotas":
			items = `{"metadata":{"name":"q","namespace":"new"},"spec":{"hard":{"pods":"10"}}}`
		case "/api/v1/namespaces/bad/resourcequotas":
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"kind":"ResourceQuotaList","apiVersion":"v1","items":[` + items + `]}`))
	}))
	defer server.Close()
	t.Setenv("KUBECONFIG", writeKubeconfig(t, server.URL))

	tests := []struct {
		name      string
		args      []string
		wantCode  int
		wantItems int
	}{
		{"all namespaces", []string{"-A"}, 0, 1},
		{"no quotas", []string{"-n", "empty"}, 0, 0},
		{"threshold without quota", []string{"-n", "empty", "--fail-above", "95"}, exitError, 0},
		{"missing quota wins over threshold", []string{"-n", "empty,a", "--fail-above", "50"}, exitError, 1},
		{"pending quota without threshold", []string{"-n", "new"}, 0, 1},
		{"pending quota with threshold", []string{"-n", "new", "--fail-above", "95"}, exitError, 1},
		{"pending quota wins over threshold", []string{"-n", "new,a", "--fail-above", "50"}, exitError, 2},
		{"context namespace", nil, 0, 1},
		{"threshold ignores context namespace", []string{"--fail-above", "95"}, exitError, -1},
		{"resource in the quota", []string{"-n", "a", "--resources", "pods", "--fail-above", "95"}, 0, 1},
		{"resource above the threshold", []string{"-n", "a", "--resources", "pods", "--fail-above", "50"}, exitQuotaExceeded, 1},
		{"unknown resource without threshold", []string{"-n", "a", "--resources", "podz"}, 0, 0},
		{"unknown resource with threshold", []string{"-A", "--resources", "pods,podz", "--fail-above", "95"}, exitError, 1},
		{"at the threshold", []string{"-A", "--fail-above", "90"}, 0, 1},
		{"above the threshold", []string{"-A", "--fail-above", "89.9"}, exitQuotaExceeded, 1},
		{"zero threshold", []string{"-A", "--fail-above", "0"}, exitQuotaExceeded, 1},
		{"read failure keeps partial output", []string{"-n", "bad,a"}, exitError, 1},
		{"read failure wins over threshold", []string{"-n", "bad,a", "--fail-above", "50"}, exitError, 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			cmd := newRootCmd()
			cmd.SetArgs(append([]string{"--context", "live", "-o", "json"}, tt.args...))
			cmd.SetOut(&out)
			cmd.SetErr(&bytes.Buffer{})

			code := 0
			if err := cmd.Execute(); err != nil {
				code = exitCode(err)
			}
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}

			if tt.wantItems < 0 { // Invalid usage prints nothing.
				if out.Len() > 0 {
					t.Errorf("stdout = %q, want nothing", out.String())
				}
				return
			}

			var got struct {
				Quotas []json.RawMessage `json:"quotas"`
			}
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatalf("stdout is not valid JSON: %v\n%s", err, out.String())
			}
			if got.Quotas == nil || len(got.Quotas) != tt.wantItems {
				t.Errorf("quotas = %s, want %d items", got.Quotas, tt.wantItems)
			}
		})
	}
}

func TestFindExceededCountsZeroLimit(t *testing.T) {
	reports := []quota.Report{quota.NewReport(&corev1.ResourceQuota{
		ObjectMeta: metav1.ObjectMeta{Name: "q", Namespace: "a"},
		Status: corev1.ResourceQuotaStatus{
			Hard: corev1.ResourceList{"services": resource.MustParse("0"), "secrets": resource.MustParse("0")},
			Used: corev1.ResourceList{"services": resource.MustParse("1")},
		},
	})}

	if got, want := findExceeded(reports, 1000), []string{"a/q services: n/a"}; !slices.Equal(got, want) {
		t.Errorf("findExceeded() = %v, want %v", got, want)
	}
}

func TestSelectResources(t *testing.T) {
	usage := func(name string) quota.Usage { return quota.Usage{Resource: corev1.ResourceName(name)} }
	reports := []quota.Report{
		{Name: "compute", Namespace: "a", Usages: []quota.Usage{usage("limits.memory"), usage("pods")}},
		{Name: "objects", Namespace: "a", Usages: []quota.Usage{usage("secrets")}},
		{Name: "new", Namespace: "b", Pending: []corev1.ResourceName{"pods", "secrets"}},
		{Name: "objects", Namespace: "c", Usages: []quota.Usage{usage("secrets")}},
	}

	selected, unmatched := selectResources(reports, []string{"pods", "podz"}, true)

	var got []string
	for _, report := range selected {
		for _, usage := range report.Usages {
			got = append(got, report.Namespace+"/"+report.Name+" "+string(usage.Resource))
		}
		for _, name := range report.Pending {
			got = append(got, report.Namespace+"/"+report.Name+" pending "+string(name))
		}
	}
	if want := []string{"a/compute pods", "b/new pending pods"}; !slices.Equal(got, want) {
		t.Errorf("selected = %q, want %q", got, want)
	}
	if len(unmatched) != 2 || !strings.Contains(unmatched[0], `"podz"`) || !strings.Contains(unmatched[1], `"c"`) {
		t.Errorf("unmatched = %q, want resource podz and namespace c", unmatched)
	}

	if _, unmatched := selectResources(reports, []string{"pods"}, false); len(unmatched) != 0 {
		t.Errorf("unmatched for all namespaces = %q, want none", unmatched)
	}
}
