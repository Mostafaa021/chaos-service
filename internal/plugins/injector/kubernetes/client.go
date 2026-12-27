package kubernetes

import (
	"context"
	"fmt"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8s "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// RestConfig reads the connection from kubeconfig, refusing any context that is
// not in the environment's allow-list (so a laptop pointed at prod can't be used).
func RestConfig(kubeconfig, context string, allowed []string) (*rest.Config, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if kubeconfig != "" {
		rules.ExplicitPath = kubeconfig
	}
	overrides := &clientcmd.ConfigOverrides{}
	if context != "" {
		overrides.CurrentContext = context
	}
	cc := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, overrides)
	raw, err := cc.RawConfig()
	if err != nil {
		return nil, fmt.Errorf("kubeconfig: %w", err)
	}
	current := raw.CurrentContext
	if context != "" {
		current = context
	}
	if current == "" {
		return nil, fmt.Errorf("kubeconfig has no current context")
	}
	if !slices.Contains(allowed, current) {
		return nil, fmt.Errorf("kube context %q is not allowed for this environment (allowed: %s)", current, strings.Join(allowed, ", "))
	}
	rc, err := cc.ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("kubeconfig: %w", err)
	}
	return rc, nil
}

// NewClient builds a clientset on RestConfig.
func NewClient(kubeconfig, context string, allowed []string) (k8s.Interface, error) {
	rc, err := RestConfig(kubeconfig, context, allowed)
	if err != nil {
		return nil, err
	}
	return k8s.NewForConfig(rc)
}

// ClusterID tells clusters apart: every one has the namespace kube-system, and
// it never gets another ID.
func ClusterID(ctx context.Context, c k8s.Interface) (string, error) {
	ns, err := c.CoreV1().Namespaces().Get(ctx, "kube-system", metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("ask the cluster for its ID: %w", err)
	}
	return string(ns.UID), nil
}

// ResolveContext returns the kube context a client built with these arguments
// would use: override if set, else the kubeconfig's current context. The CLI
// records it in the run record, so cleanup later talks to the same cluster
// even if the kubeconfig's current context has changed since.
func ResolveContext(kubeconfig, override string) (string, error) {
	if override != "" {
		return override, nil
	}
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if kubeconfig != "" {
		rules.ExplicitPath = kubeconfig
	}
	raw, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{}).RawConfig()
	if err != nil {
		return "", fmt.Errorf("kubeconfig: %w", err)
	}
	if raw.CurrentContext == "" {
		return "", fmt.Errorf("kubeconfig has no current context")
	}
	return raw.CurrentContext, nil
}
