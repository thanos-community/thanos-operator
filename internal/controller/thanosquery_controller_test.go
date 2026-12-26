package controller

import (
	"context"
	"errors"
	"testing"

	"github.com/go-logr/logr"
	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"

	monitoringthanosiov1alpha1 "github.com/thanos-community/thanos-operator/api/v1alpha1"
	"github.com/thanos-community/thanos-operator/internal/pkg/metrics"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// The querier Deployment mounts the endpoint ConfigMap. When that ConfigMap
// cannot be written, the Deployment must not be written either, or new pods
// would wait on a volume that does not exist.
func TestQuerySyncStopsWhenEndpointConfigMapFails(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, appsv1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, policyv1.AddToScheme(scheme))
	require.NoError(t, monitoringthanosiov1alpha1.AddToScheme(scheme))
	require.NoError(t, monitoringv1.AddToScheme(scheme))

	query := &monitoringthanosiov1alpha1.ThanosQuery{
		ObjectMeta: metav1.ObjectMeta{Name: "q", Namespace: "ns", UID: "query-uid"},
		Spec:       monitoringthanosiov1alpha1.ThanosQuerySpec{Replicas: 1},
	}

	for _, tc := range []struct {
		name           string
		failConfigMaps bool
	}{
		{name: "configmap write fails", failConfigMaps: true},
		{name: "configmap write succeeds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(query.DeepCopy()).
				WithInterceptorFuncs(interceptor.Funcs{
					Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
						if _, ok := obj.(*corev1.ConfigMap); ok && tc.failConfigMaps {
							return errors.New("injected configmap failure")
						}
						return c.Create(ctx, obj, opts...)
					},
				}).
				Build()

			reg := prometheus.NewRegistry()
			r := NewThanosQueryReconciler(Config{
				InstrumentationConfig: InstrumentationConfig{
					Logger:          logr.Discard(),
					EventRecorder:   events.NewFakeRecorder(100),
					MetricsRegistry: reg,
					CommonMetrics:   metrics.NewCommonMetrics(reg),
				},
			}, c, scheme)

			err := r.syncResources(context.Background(), *query)
			deployment := &appsv1.Deployment{}
			getErr := c.Get(context.Background(), client.ObjectKey{Name: QueryNameFromParent("q"), Namespace: "ns"}, deployment)

			if tc.failConfigMaps {
				require.ErrorContains(t, err, "ConfigMaps")
				require.True(t, apierrors.IsNotFound(getErr), "deployment was written: %v", getErr)
				return
			}
			require.NoError(t, err)
			require.NoError(t, getErr)
			cm := &corev1.ConfigMap{}
			require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: QueryNameFromParent("q"), Namespace: "ns"}, cm))
			require.Equal(t, "endpoints: []\n", cm.Data["endpoints.yaml"])

			// With no StoreAPI services every endpoint type reports zero,
			// rather than being absent or keeping a stale count.
			require.Equal(t, 4, testutil.CollectAndCount(r.metrics.EndpointsConfigured, "thanos_operator_query_endpoints_configured"))
			require.Equal(t, 0.0, testutil.ToFloat64(r.metrics.EndpointsConfigured.WithLabelValues("operator.thanos.io/endpoint-strict", "q", "ns")))
		})
	}
}
