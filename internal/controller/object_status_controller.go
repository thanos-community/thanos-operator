/*
Copyright 2024.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"
	"errors"
	"fmt"

	"github.com/go-logr/logr"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/client-go/util/retry"

	monitoringthanosiov1alpha1 "github.com/thanos-community/thanos-operator/api/v1alpha1"
	"github.com/thanos-community/thanos-operator/internal/pkg/handlers"
	manifests "github.com/thanos-community/thanos-operator/internal/pkg/manifests"
	compactbldr "github.com/thanos-community/thanos-operator/internal/pkg/manifests/compact"
	querybldr "github.com/thanos-community/thanos-operator/internal/pkg/manifests/query"
	queryfrontendbldr "github.com/thanos-community/thanos-operator/internal/pkg/manifests/queryfrontend"
	receivebldr "github.com/thanos-community/thanos-operator/internal/pkg/manifests/receive"
	rulerbldr "github.com/thanos-community/thanos-operator/internal/pkg/manifests/ruler"
	storebldr "github.com/thanos-community/thanos-operator/internal/pkg/manifests/store"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// Define condition types and reasons
const (
	ConditionReady  = "Ready"
	ConditionPaused = "Paused"

	ReasonReconcileComplete = "ReconcileComplete"
	ReasonReconcileError    = "ReconcileError"
	ReasonPaused            = "Paused"

	DefaultName = "default"
)

func setReconciliationCondition(conditions *[]metav1.Condition, generation int64, condition metav1.Condition) {
	condition.ObservedGeneration = generation
	meta.SetStatusCondition(conditions, condition)
	// Ready conditions are written only after the pause check.
	if condition.Type == ConditionReady {
		meta.RemoveStatusCondition(conditions, ConditionPaused)
	}
}

var thanosOwnerKinds = map[string]struct{}{
	"ThanosQuery":   {},
	"ThanosReceive": {},
	"ThanosCompact": {},
	"ThanosStore":   {},
	"ThanosRuler":   {},
}

// ObjectStatusReconciler reconciles replica status fields of Thanos operator CRs.
type ObjectStatusReconciler struct {
	client.Client
	Scheme *runtime.Scheme

	logger logr.Logger
	// metrics  controllermetrics.ThanosQueryMetrics
	recorder events.EventRecorder

	handler *handlers.Handler
}

// NewObjectStatusReconciler returns a reconciler for Thanos CR replica status.
func NewObjectStatusReconciler(conf Config, client client.Client, scheme *runtime.Scheme) *ObjectStatusReconciler {
	return &ObjectStatusReconciler{
		Client:   client,
		Scheme:   scheme,
		logger:   conf.InstrumentationConfig.Logger,
		recorder: conf.InstrumentationConfig.EventRecorder,
		handler:  handlers.NewHandler(client, scheme, conf.InstrumentationConfig.Logger),
	}
}

//+kubebuilder:rbac:groups=monitoring.thanos.io,resources=thanosqueries,verbs=get;list;watch
//+kubebuilder:rbac:groups=monitoring.thanos.io,resources=thanosqueries/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=monitoring.thanos.io,resources=thanosreceives,verbs=get;list;watch
//+kubebuilder:rbac:groups=monitoring.thanos.io,resources=thanosreceives/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=monitoring.thanos.io,resources=thanosstores,verbs=get;list;watch
//+kubebuilder:rbac:groups=monitoring.thanos.io,resources=thanosstores/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=monitoring.thanos.io,resources=thanoscompacts,verbs=get;list;watch
//+kubebuilder:rbac:groups=monitoring.thanos.io,resources=thanoscompacts/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=monitoring.thanos.io,resources=thanosrulers,verbs=get;list;watch
//+kubebuilder:rbac:groups=monitoring.thanos.io,resources=thanosrulers/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=apps,resources=statefulsets;deployments,verbs=get;list;watch

// Reconcile updates replica status for the Thanos CRs identified by req.
//
// Requests carry only a namespace and name, and CRs of different kinds may share
// a name, so every kind that exists under the key is refreshed.
func (r *ObjectStatusReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return ctrl.Result{}, errors.Join(
		r.reconcileThanosQueryStatus(ctx, req),
		r.reconcileThanosReceiveStatus(ctx, req),
		r.reconcileThanosCompactStatus(ctx, req),
		r.reconcileThanosRulerStatus(ctx, req),
		r.reconcileThanosStoreStatus(ctx, req),
	)
}

// SetupWithManager sets up the controller with the Manager.
func (r *ObjectStatusReconciler) SetupWithManager(mgr ctrl.Manager) error {
	enqueueSelf := handler.EnqueueRequestsFromMapFunc(func(_ context.Context, obj client.Object) []reconcile.Request {
		return []reconcile.Request{{NamespacedName: types.NamespacedName{
			Name:      obj.GetName(),
			Namespace: obj.GetNamespace(),
		}}}
	})

	return ctrl.NewControllerManagedBy(mgr).
		Named("object_status_controller").
		Watches(&monitoringthanosiov1alpha1.ThanosQuery{}, enqueueSelf).
		Watches(&monitoringthanosiov1alpha1.ThanosCompact{}, enqueueSelf).
		Watches(&monitoringthanosiov1alpha1.ThanosReceive{}, enqueueSelf).
		Watches(&monitoringthanosiov1alpha1.ThanosStore{}, enqueueSelf).
		Watches(&monitoringthanosiov1alpha1.ThanosRuler{}, enqueueSelf).
		Watches(
			&appsv1.Deployment{},
			r.enqueueForWorkload(),
			builder.WithPredicates(predicate.NewPredicateFuncs(isThanosManagedWorkload)),
		).
		Watches(
			&appsv1.StatefulSet{},
			r.enqueueForWorkload(),
			builder.WithPredicates(predicate.NewPredicateFuncs(isThanosManagedWorkload)),
		).
		Complete(r)
}

func isThanosManagedWorkload(obj client.Object) bool {
	labels := obj.GetLabels()
	if labels == nil {
		return false
	}
	return labels[manifests.ManagedByLabel] == manifests.DefaultManagedByLabel &&
		labels[manifests.PartOfLabel] == manifests.DefaultPartOfLabel
}

func (r *ObjectStatusReconciler) enqueueForWorkload() handler.EventHandler {
	return handler.EnqueueRequestsFromMapFunc(func(_ context.Context, obj client.Object) []reconcile.Request {
		for _, ownerRef := range obj.GetOwnerReferences() {
			if _, ok := thanosOwnerKinds[ownerRef.Kind]; !ok {
				continue
			}
			return []reconcile.Request{{
				NamespacedName: types.NamespacedName{
					Name:      ownerRef.Name,
					Namespace: obj.GetNamespace(),
				},
			}}
		}
		return nil
	})
}

// patchReplicaStatus re-reads the object, applies apply to it and writes the status
// back if apply reports a change. The write carries the resourceVersion, so it never
// overwrites a concurrent condition update; conflicts are retried with a fresh read.
func (r *ObjectStatusReconciler) patchReplicaStatus(ctx context.Context, key types.NamespacedName, obj client.Object, apply func(client.Object) bool) error {
	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		latest := obj.DeepCopyObject().(client.Object)
		if err := r.Get(ctx, key, latest); err != nil {
			return err
		}

		if !apply(latest) {
			return nil
		}

		// Use Update rather than Patch: DeploymentStatus CRD fields are required when
		// querierStatus/routerStatus is set, and merge patches can omit zero values.
		return r.Status().Update(ctx, latest)
	})
}

type stats struct {
	name                string
	labels              map[string]string
	containerNames      []string
	availableReplicas   int32
	replicas            int32
	readyReplicas       int32
	updatedReplicas     int32
	unavailableReplicas int32
	currentReplicas     int32
}

func (r *ObjectStatusReconciler) getDeploymentStatuses(ctx context.Context, object client.Object) ([]stats, error) {
	var deploymentList appsv1.DeploymentList
	if err := r.List(ctx, &deploymentList, client.InNamespace(object.GetNamespace())); err != nil {
		return nil, fmt.Errorf("list deployments: %w", err)
	}

	gvk := object.GetObjectKind().GroupVersionKind()
	s := make([]stats, 0)
	for _, deployment := range deploymentList.Items {
		if !isOwnedBy(deployment.OwnerReferences, gvk, object) {
			continue
		}

		containerNames := make([]string, 0, len(deployment.Spec.Template.Spec.Containers))
		for _, container := range deployment.Spec.Template.Spec.Containers {
			containerNames = append(containerNames, container.Name)
		}

		s = append(s, stats{
			name:                deployment.Name,
			labels:              deployment.Labels,
			containerNames:      containerNames,
			availableReplicas:   deployment.Status.AvailableReplicas,
			replicas:            deployment.Status.Replicas,
			updatedReplicas:     deployment.Status.UpdatedReplicas,
			unavailableReplicas: deployment.Status.UnavailableReplicas,
			readyReplicas:       deployment.Status.ReadyReplicas,
		})
	}

	return s, nil
}

func (r *ObjectStatusReconciler) getStatefulsetStatuses(ctx context.Context, object client.Object) ([]stats, error) {
	var statefulsetList appsv1.StatefulSetList
	if err := r.List(ctx, &statefulsetList, client.InNamespace(object.GetNamespace())); err != nil {
		return nil, fmt.Errorf("list statefulsets: %w", err)
	}

	gvk := object.GetObjectKind().GroupVersionKind()
	s := make([]stats, 0)
	for _, statefulset := range statefulsetList.Items {
		if !isOwnedBy(statefulset.OwnerReferences, gvk, object) {
			continue
		}

		containerNames := make([]string, 0, len(statefulset.Spec.Template.Spec.Containers))
		for _, container := range statefulset.Spec.Template.Spec.Containers {
			containerNames = append(containerNames, container.Name)
		}

		s = append(s, stats{
			name:              statefulset.Name,
			labels:            statefulset.Labels,
			containerNames:    containerNames,
			availableReplicas: statefulset.Status.AvailableReplicas,
			replicas:          statefulset.Status.Replicas,
			updatedReplicas:   statefulset.Status.UpdatedReplicas,
			readyReplicas:     statefulset.Status.ReadyReplicas,
			currentReplicas:   statefulset.Status.CurrentReplicas,
		})
	}

	return s, nil
}

func isOwnedBy(ownerRefs []metav1.OwnerReference, gvk schema.GroupVersionKind, owner client.Object) bool {
	for _, ownerRef := range ownerRefs {
		if ownerRef.APIVersion == gvk.GroupVersion().String() &&
			ownerRef.Kind == gvk.Kind &&
			ownerRef.UID == owner.GetUID() &&
			ownerRef.Name == owner.GetName() {
			return true
		}
	}
	return false
}

func toDeploymentStatus(s stats) monitoringthanosiov1alpha1.DeploymentStatus {
	return monitoringthanosiov1alpha1.DeploymentStatus{
		AvailableReplicas:   s.availableReplicas,
		Replicas:            s.replicas,
		UpdatedReplicas:     s.updatedReplicas,
		UnavailableReplicas: s.unavailableReplicas,
		ReadyReplicas:       s.readyReplicas,
	}
}

func toStatefulSetStatus(s stats) monitoringthanosiov1alpha1.StatefulSetStatus {
	return monitoringthanosiov1alpha1.StatefulSetStatus{
		AvailableReplicas: s.availableReplicas,
		Replicas:          s.replicas,
		UpdatedReplicas:   s.updatedReplicas,
		ReadyReplicas:     s.readyReplicas,
		CurrentReplicas:   s.currentReplicas,
	}
}

// statusChanged compares status snapshots with semantic equality, so a nil map
// decoded from the API (omitempty) equals the empty map we rebuild.
func statusChanged(original, current any) bool {
	return !equality.Semantic.DeepEqual(original, current)
}

func (r *ObjectStatusReconciler) reconcileThanosQueryStatus(ctx context.Context, req ctrl.Request) error {
	query := &monitoringthanosiov1alpha1.ThanosQuery{}
	if err := r.Get(ctx, req.NamespacedName, query); err != nil {
		return client.IgnoreNotFound(err)
	}

	deploymentStatuses, err := r.getDeploymentStatuses(ctx, query)
	if err != nil {
		return fmt.Errorf("ThanosQuery %s: %w", req.NamespacedName, err)
	}

	err = r.patchReplicaStatus(ctx, req.NamespacedName, query, func(obj client.Object) bool {
		query := obj.(*monitoringthanosiov1alpha1.ThanosQuery)
		original := query.Status.DeepCopy()

		// Reset first so counts do not outlive a deleted workload.
		query.Status.Querier = monitoringthanosiov1alpha1.DeploymentStatus{}
		query.Status.QueryFrontend = monitoringthanosiov1alpha1.DeploymentStatus{}
		for _, status := range deploymentStatuses {
			for _, containerName := range status.containerNames {
				switch containerName {
				case querybldr.Name:
					query.Status.Querier = toDeploymentStatus(status)
				case queryfrontendbldr.Name:
					query.Status.QueryFrontend = toDeploymentStatus(status)
				}
			}
		}

		return statusChanged(original, &query.Status)
	})
	if err != nil {
		return fmt.Errorf("update ThanosQuery %s replica status: %w", req.NamespacedName, err)
	}
	return nil
}

func (r *ObjectStatusReconciler) reconcileThanosReceiveStatus(ctx context.Context, req ctrl.Request) error {
	receive := &monitoringthanosiov1alpha1.ThanosReceive{}
	if err := r.Get(ctx, req.NamespacedName, receive); err != nil {
		return client.IgnoreNotFound(err)
	}

	deploymentStatuses, err := r.getDeploymentStatuses(ctx, receive)
	if err != nil {
		return fmt.Errorf("ThanosReceive %s: %w", req.NamespacedName, err)
	}
	statefulsetStatuses, err := r.getStatefulsetStatuses(ctx, receive)
	if err != nil {
		return fmt.Errorf("ThanosReceive %s: %w", req.NamespacedName, err)
	}

	err = r.patchReplicaStatus(ctx, req.NamespacedName, receive, func(obj client.Object) bool {
		receive := obj.(*monitoringthanosiov1alpha1.ThanosReceive)
		original := receive.Status.DeepCopy()

		receive.Status.Router = monitoringthanosiov1alpha1.DeploymentStatus{}
		for _, status := range deploymentStatuses {
			for _, containerName := range status.containerNames {
				if containerName == receivebldr.RouterComponentName {
					receive.Status.Router = toDeploymentStatus(status)
				}
			}
		}

		receive.Status.HashringStatus = make(map[string]monitoringthanosiov1alpha1.StatefulSetStatus)
		for _, status := range statefulsetStatuses {
			for _, containerName := range status.containerNames {
				if containerName == receivebldr.IngestComponentName {
					hashringName := status.labels[manifests.HashringLabel]
					if hashringName == "" {
						hashringName = DefaultName
					}
					receive.Status.HashringStatus[hashringName] = toStatefulSetStatus(status)
				}
			}
		}

		return statusChanged(original, &receive.Status)
	})
	if err != nil {
		return fmt.Errorf("update ThanosReceive %s replica status: %w", req.NamespacedName, err)
	}
	return nil
}

func (r *ObjectStatusReconciler) reconcileThanosCompactStatus(ctx context.Context, req ctrl.Request) error {
	compact := &monitoringthanosiov1alpha1.ThanosCompact{}
	if err := r.Get(ctx, req.NamespacedName, compact); err != nil {
		return client.IgnoreNotFound(err)
	}

	statefulsetStatuses, err := r.getStatefulsetStatuses(ctx, compact)
	if err != nil {
		return fmt.Errorf("ThanosCompact %s: %w", req.NamespacedName, err)
	}

	err = r.patchReplicaStatus(ctx, req.NamespacedName, compact, func(obj client.Object) bool {
		compact := obj.(*monitoringthanosiov1alpha1.ThanosCompact)
		original := compact.Status.DeepCopy()

		compact.Status.ShardStatuses = make(map[string]monitoringthanosiov1alpha1.StatefulSetStatus)
		for _, status := range statefulsetStatuses {
			for _, containerName := range status.containerNames {
				if containerName != compactbldr.Name {
					continue
				}

				shardName, ok := status.labels[manifests.ShardLabel]
				if !ok {
					shardName = DefaultName
				}
				compact.Status.ShardStatuses[shardName] = toStatefulSetStatus(status)
			}
		}

		return statusChanged(original, &compact.Status)
	})
	if err != nil {
		return fmt.Errorf("update ThanosCompact %s replica status: %w", req.NamespacedName, err)
	}
	return nil
}

func (r *ObjectStatusReconciler) reconcileThanosRulerStatus(ctx context.Context, req ctrl.Request) error {
	ruler := &monitoringthanosiov1alpha1.ThanosRuler{}
	if err := r.Get(ctx, req.NamespacedName, ruler); err != nil {
		return client.IgnoreNotFound(err)
	}

	statefulsetStatuses, err := r.getStatefulsetStatuses(ctx, ruler)
	if err != nil {
		return fmt.Errorf("ThanosRuler %s: %w", req.NamespacedName, err)
	}

	err = r.patchReplicaStatus(ctx, req.NamespacedName, ruler, func(obj client.Object) bool {
		ruler := obj.(*monitoringthanosiov1alpha1.ThanosRuler)
		original := ruler.Status.DeepCopy()

		ruler.Status.StatefulSetStatus = monitoringthanosiov1alpha1.StatefulSetStatus{}
		for _, status := range statefulsetStatuses {
			for _, containerName := range status.containerNames {
				if containerName == rulerbldr.Name {
					ruler.Status.StatefulSetStatus = toStatefulSetStatus(status)
				}
			}
		}

		return statusChanged(original, &ruler.Status)
	})
	if err != nil {
		return fmt.Errorf("update ThanosRuler %s replica status: %w", req.NamespacedName, err)
	}
	return nil
}

func (r *ObjectStatusReconciler) reconcileThanosStoreStatus(ctx context.Context, req ctrl.Request) error {
	store := &monitoringthanosiov1alpha1.ThanosStore{}
	if err := r.Get(ctx, req.NamespacedName, store); err != nil {
		return client.IgnoreNotFound(err)
	}

	statefulsetStatuses, err := r.getStatefulsetStatuses(ctx, store)
	if err != nil {
		return fmt.Errorf("ThanosStore %s: %w", req.NamespacedName, err)
	}

	err = r.patchReplicaStatus(ctx, req.NamespacedName, store, func(obj client.Object) bool {
		store := obj.(*monitoringthanosiov1alpha1.ThanosStore)
		original := store.Status.DeepCopy()

		store.Status.ShardStatuses = make(map[string]monitoringthanosiov1alpha1.StatefulSetStatus)
		for _, status := range statefulsetStatuses {
			for _, containerName := range status.containerNames {
				if containerName != storebldr.Name {
					continue
				}

				shardName, ok := status.labels[manifests.ShardLabel]
				if !ok {
					shardName = DefaultName
				}
				store.Status.ShardStatuses[shardName] = toStatefulSetStatus(status)
			}
		}

		return statusChanged(original, &store.Status)
	})
	if err != nil {
		return fmt.Errorf("update ThanosStore %s replica status: %w", req.NamespacedName, err)
	}
	return nil
}
