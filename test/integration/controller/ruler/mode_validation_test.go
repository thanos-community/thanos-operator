package ruler

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/thanos-community/thanos-operator/api/v1alpha1"
)

var _ = Describe("Ruler mode validation", func() {
	stateful := map[string]any{
		"objectStorageConfig": map[string]any{"name": "object-storage", "key": "config.yaml"},
	}
	stateless := map[string]any{}
	validStateful := map[string]any{"type": "Stateful", "stateful": stateful}

	DescribeTable("validates mode on create and update", func(mode map[string]any, valid bool) {
		namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "ruler-mode-"}}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		newRuler := func(name string, mode map[string]any) *unstructured.Unstructured {
			object := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": v1alpha1.GroupVersion.String(),
				"kind":       "ThanosRuler",
				"metadata":   map[string]any{"name": name, "namespace": namespace.Name},
				"spec": map[string]any{
					"paused":          true,
					"alertmanagerURL": "http://alertmanager.example.com:9093",
					"storage":         map[string]any{"size": "1Gi"},
				},
			}}
			Expect(unstructured.SetNestedMap(object.Object, mode, "spec", "rulerMode")).To(Succeed())
			return object
		}
		checkResult := func(err error) {
			GinkgoHelper()
			if valid {
				Expect(err).NotTo(HaveOccurred())
			} else {
				Expect(apierrors.IsInvalid(err)).To(BeTrue(), "expected invalid mode, got %v", err)
				Expect(err.Error()).To(ContainSubstring("spec.rulerMode"))
			}
		}

		candidate := newRuler("create", mode)
		checkResult(k8sClient.Create(ctx, candidate))
		if valid {
			expectedType := "Stateful"
			if value, ok := mode["type"]; ok {
				expectedType = value.(string)
			}
			actualType, found, err := unstructured.NestedString(candidate.Object, "spec", "rulerMode", "type")
			Expect(err).NotTo(HaveOccurred())
			Expect(found).To(BeTrue())
			Expect(actualType).To(Equal(expectedType))
		}

		baseline := newRuler("update", validStateful)
		Expect(k8sClient.Create(ctx, baseline)).To(Succeed())
		Expect(unstructured.SetNestedMap(baseline.Object, mode, "spec", "rulerMode")).To(Succeed())
		checkResult(k8sClient.Update(ctx, baseline))
	},
		Entry("Stateful with stateful config", validStateful, true),
		Entry("Stateless with stateless config", map[string]any{"type": "Stateless", "stateless": stateless}, true),
		Entry("default type with stateful config", map[string]any{"stateful": stateful}, true),
		Entry("Stateful without a branch", map[string]any{"type": "Stateful"}, false),
		Entry("Stateless without a branch", map[string]any{"type": "Stateless"}, false),
		Entry("Stateful with only stateless config", map[string]any{"type": "Stateful", "stateless": stateless}, false),
		Entry("Stateless with only stateful config", map[string]any{"type": "Stateless", "stateful": stateful}, false),
		Entry("both branches for Stateful", map[string]any{"type": "Stateful", "stateful": stateful, "stateless": stateless}, false),
		Entry("both branches for Stateless", map[string]any{"type": "Stateless", "stateful": stateful, "stateless": stateless}, false),
		Entry("default type with only stateless config", map[string]any{"stateless": stateless}, false),
		Entry("unknown type", map[string]any{"type": "Other"}, false),
	)
})
