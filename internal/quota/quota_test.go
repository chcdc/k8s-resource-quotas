package quota

import (
	"bytes"
	"errors"
	"math"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestPercentage(t *testing.T) {
	tests := []struct {
		name, used, hard string
		want             float64
		ok               bool
	}{
		{"mixed cpu units", "1500m", "4", 37.5, true},
		{"mixed memory units", "512Mi", "1Gi", 50, true},
		{"over the limit", "15", "10", 150, true},
		{"nothing used", "0", "10", 0, true},
		{"zero limit, nothing used", "0", "0", 0, true},
		{"zero limit, something used", "1", "0", 0, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			usage := Usage{Used: resource.MustParse(tt.used), Hard: resource.MustParse(tt.hard)}
			got, ok := usage.Percentage()
			if math.Abs(got-tt.want) > 1e-9 || ok != tt.ok {
				t.Errorf("Percentage() = %v, %v; want %v, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestFormatQuantity(t *testing.T) {
	tests := []struct {
		resource, quantity, want string
	}{
		{"limits.memory", "7Gi", "7Gi"},
		{"limits.memory", "1610612736", "1.50Gi"},
		{"requests.memory", "1536", "1.50Ki"},
		{"memory", "512", "512"},
		{"requests.storage", "1649267441664", "1.50Ti"},
		{"requests.ephemeral-storage", "1572864", "1.50Mi"},
		{"gold.storageclass.storage.k8s.io/requests.storage", "1610612736", "1.50Gi"},
		{"requests.hugepages-2Mi", "2097152", "2.00Mi"},
		{"requests.cpu", "1500m", "1500m"},
		{"pods", "2000001", "2000001"},
		{"count/deployments.apps", "2000001", "2000001"},
	}

	for _, tt := range tests {
		t.Run(tt.resource+"="+tt.quantity, func(t *testing.T) {
			got := formatQuantity(corev1.ResourceName(tt.resource), resource.MustParse(tt.quantity))
			if got != tt.want {
				t.Errorf("formatQuantity() = %q, want %q", got, tt.want)
			}
		})
	}
}

func sampleQuota() *corev1.ResourceQuota {
	return &corev1.ResourceQuota{
		ObjectMeta: metav1.ObjectMeta{Name: "compute", Namespace: "prod"},
		Status: corev1.ResourceQuotaStatus{
			Hard: corev1.ResourceList{
				"requests.cpu":           resource.MustParse("4"),
				"limits.memory":          resource.MustParse("8Gi"),
				"pods":                   resource.MustParse("10"),
				"services":               resource.MustParse("0"),
				"count/deployments.apps": resource.MustParse("5"),
			},
			Used: corev1.ResourceList{
				"requests.cpu":  resource.MustParse("1500m"),
				"limits.memory": resource.MustParse("7Gi"),
				"pods":          resource.MustParse("9"),
				"services":      resource.MustParse("1"),
			},
		},
	}
}

func TestWriteTable(t *testing.T) {
	const want = `Name:       compute
Namespace:  prod

RESOURCE                 USED    HARD   PERCENTAGE
count/deployments.apps   0       5      0.0%
limits.memory            7Gi     8Gi    87.5%
pods                     9       10     90.0%
requests.cpu             1500m   4      37.5%
services                 1       0      n/a

`

	// Map iteration order is random, so one run could pass by luck.
	for range 50 {
		var out bytes.Buffer
		if err := WriteTable(&out, NewReport(sampleQuota())); err != nil {
			t.Fatal(err)
		}
		if out.String() != want {
			t.Fatalf("WriteTable() =\n%s\nwant:\n%s", out.String(), want)
		}
	}
}

func TestNewReportFindsPending(t *testing.T) {
	list := func(value string) corev1.ResourceList {
		return corev1.ResourceList{"pods": resource.MustParse(value)}
	}
	tests := []struct {
		name   string
		status corev1.ResourceQuotaStatus
		want   []corev1.ResourceName
	}{
		{"computed", corev1.ResourceQuotaStatus{Hard: list("10"), Used: list("0")}, nil},
		{"empty status", corev1.ResourceQuotaStatus{}, []corev1.ResourceName{"pods"}},
		{"no usage", corev1.ResourceQuotaStatus{Hard: list("10")}, []corev1.ResourceName{"pods"}},
		{"limit changed", corev1.ResourceQuotaStatus{Hard: list("20"), Used: list("0")}, []corev1.ResourceName{"pods"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := NewReport(&corev1.ResourceQuota{
				Spec:   corev1.ResourceQuotaSpec{Hard: list("10")},
				Status: tt.status,
			})
			if !slices.Equal(report.Pending, tt.want) {
				t.Errorf("Pending = %v, want %v", report.Pending, tt.want)
			}
		})
	}
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestWriteTableReturnsWriterError(t *testing.T) {
	want := errors.New("broken pipe")
	if err := WriteTable(failingWriter{want}, NewReport(sampleQuota())); !errors.Is(err, want) {
		t.Errorf("WriteTable() error = %v, want %v", err, want)
	}
}
