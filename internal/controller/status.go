package controller

import (
	"context"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// patchObjectStatus re-reads obj, applies mutate to the latest copy, and patches only the
// fields changed by mutate. This avoids clobbering concurrent status writers.
//
// A JSON merge patch replaces list fields such as conditions wholesale, so the patch
// carries the resourceVersion it was computed from: if the read was stale (for example
// the cache has not yet seen our previous write) the API server rejects it with a
// conflict and we retry from a fresh read instead of silently dropping entries.
func patchObjectStatus[T client.Object](ctx context.Context, c client.Client, key types.NamespacedName, obj T, mutate func(T) error) error {
	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		if err := c.Get(ctx, key, obj); err != nil {
			return err
		}

		original := obj.DeepCopyObject().(T)
		if err := mutate(obj); err != nil {
			return err
		}

		return c.Status().Patch(ctx, obj, client.MergeFromWithOptions(original, client.MergeFromWithOptimisticLock{}))
	})
}
