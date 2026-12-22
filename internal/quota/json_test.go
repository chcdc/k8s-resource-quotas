package quota

import (
	"bytes"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func TestWriteJSON(t *testing.T) {
	reports := []Report{{
		Name:      "compute",
		Namespace: "prod",
		Usages: []Usage{
			{Resource: corev1.ResourceLimitsMemory, Used: resource.MustParse("1610612736"), Hard: resource.MustParse("3Gi")},
			{Resource: corev1.ResourceServices, Used: resource.MustParse("1"), Hard: resource.MustParse("0")},
		},
	}}
	const want = `{
  "quotas": [
    {
      "name": "compute",
      "namespace": "prod",
      "usages": [
        {
          "resource": "limits.memory",
          "used": "1610612736",
          "hard": "3Gi",
          "percentage": 50
        },
        {
          "resource": "services",
          "used": "1",
          "hard": "0",
          "percentage": null
        }
      ]
    }
  ]
}
`

	var out bytes.Buffer
	if err := WriteJSON(&out, reports); err != nil {
		t.Fatal(err)
	}
	if out.String() != want {
		t.Errorf("WriteJSON() =\n%s\nwant:\n%s", out.String(), want)
	}
}
