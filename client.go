package main

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// quotaLister lists the quotas of a namespace, or of all of them when the
// namespace is metav1.NamespaceAll.
type quotaLister interface {
	ListQuotas(ctx context.Context, namespace string) ([]corev1.ResourceQuota, error)
}

type restLister struct {
	client rest.Interface
}

// newLister follows kubectl's lookup order: the explicit path, then
// $KUBECONFIG, then ~/.kube/config. An empty kubeContext means the current one. It also returns the
// namespace set in the context, or "default".
//
// It registers only the core API. The full clientset in client-go/kubernetes
// compiles every Kubernetes API group, which makes builds several times slower.
func newLister(kubeconfig, kubeContext string) (quotaLister, string, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = kubeconfig
	overrides := &clientcmd.ConfigOverrides{CurrentContext: kubeContext}

	clientConfig := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, overrides)
	config, err := clientConfig.ClientConfig()
	if err != nil {
		return nil, "", fmt.Errorf("loading kubeconfig: %w", err)
	}
	namespace, _, err := clientConfig.Namespace()
	if err != nil {
		return nil, "", fmt.Errorf("reading namespace from kubeconfig: %w", err)
	}

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		return nil, "", fmt.Errorf("registering core API types: %w", err)
	}

	config.GroupVersion = &corev1.SchemeGroupVersion
	config.APIPath = "/api"
	config.NegotiatedSerializer = serializer.NewCodecFactory(scheme).WithoutConversion()
	if config.UserAgent == "" {
		config.UserAgent = rest.DefaultKubernetesUserAgent()
	}

	client, err := rest.RESTClientFor(config)
	if err != nil {
		return nil, "", fmt.Errorf("creating Kubernetes client: %w", err)
	}

	return restLister{client: client}, namespace, nil
}

func (l restLister) ListQuotas(ctx context.Context, namespace string) ([]corev1.ResourceQuota, error) {
	var list corev1.ResourceQuotaList
	err := l.client.Get().
		NamespaceIfScoped(namespace, namespace != metav1.NamespaceAll).
		Resource("resourcequotas").
		Do(ctx).
		Into(&list)
	if err != nil {
		return nil, err
	}

	return list.Items, nil
}
