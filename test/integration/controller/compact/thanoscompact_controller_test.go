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

package compact

import (
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	monitoringthanosiov1alpha1 "github.com/thanos-community/thanos-operator/api/v1alpha1"

	"github.com/thanos-community/thanos-operator/internal/pkg/manifests"
	"github.com/thanos-community/thanos-operator/internal/pkg/manifests/compact"
	"github.com/thanos-community/thanos-operator/test/utils"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var _ = Describe("ThanosCompact Controller", func() {
	Context("When reconciling a resource", func() {
		const resourceName = "test-compact-resource"

		ctx := context.Background()

		// each spec gets its own namespace so specs stay isolated and need no
		// teardown (envtest has no namespace controller to reap them anyway)
		var ns string

		shardOne := compact.Options{
			Options: manifests.Options{
				Owner: resourceName,
			},
			ShardName: ptr.To("someone")}.GetGeneratedResourceName()
		shardTwo := compact.Options{
			Options: manifests.Options{
				Owner: resourceName,
			},
			ShardName: ptr.To("anyone-else")}.GetGeneratedResourceName()

		BeforeEach(func() {
			By("creating a unique namespace and objstore secret")
			namespace := &corev1.Namespace{
				ObjectMeta: metav1.ObjectMeta{GenerateName: "thanos-compact-test-"},
			}
			Expect(k8sClient.Create(ctx, namespace)).Should(Succeed())
			ns = namespace.Name

			Expect(k8sClient.Create(ctx, &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "thanos-objstore",
					Namespace: ns,
				},
				StringData: map[string]string{
					"thanos.yaml": `type: S3
config:
  bucket: test
  endpoint: http://localhost:9000
  access_key: Cheesecake
  secret_key: supersecret
  http_config:
    insecure_skip_verify: false
`,
				},
			})).Should(Succeed())
		})

		It("should reconcile correctly", func() {

			resource := &monitoringthanosiov1alpha1.ThanosCompact{
				ObjectMeta: metav1.ObjectMeta{
					Name:      resourceName,
					Namespace: ns,
					Annotations: map[string]string{
						"compact-meta": "annotation",
					},
				},
				Spec: monitoringthanosiov1alpha1.ThanosCompactSpec{
					CommonFields: monitoringthanosiov1alpha1.CommonFields{
						Labels: map[string]string{"some-label": "xyz"},
						Annotations: map[string]string{
							"compact-spec": "annotation",
						},
					},
					ShardingConfig: []monitoringthanosiov1alpha1.ShardingConfig{
						{
							ShardName: "someone",
							ExternalLabelSharding: []monitoringthanosiov1alpha1.ExternalLabelShardingConfig{
								{

									Label: "tenant_id",
									Value: "someone",
								},
							},
						},
						{
							ShardName: "anyone-else",
							ExternalLabelSharding: []monitoringthanosiov1alpha1.ExternalLabelShardingConfig{
								{

									Label: "tenant_id",
									Value: "anyone-else",
								},
							},
						},
					},
					StorageConfiguration: monitoringthanosiov1alpha1.StorageConfiguration{
						Size: resource.MustParse("1Gi"),
					},
					ObjectStorageConfig: monitoringthanosiov1alpha1.ObjectStorageConfig{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: "thanos-objstore",
						},
						Key: "thanos.yaml",
					},
					Additional: monitoringthanosiov1alpha1.Additional{
						Containers: []corev1.Container{
							{
								Name:  "jaeger-agent",
								Image: "jaegertracing/jaeger-agent:1.22",
								Args:  []string{"--reporter.grpc.host-port=jaeger-collector:14250"},
							},
						},
					},
				},
			}

			By("setting up the thanos compact resources", func() {
				Expect(k8sClient.Create(context.Background(), resource)).Should(Succeed())
				verifier := utils.Verifier{}.WithStatefulSet().WithService().WithServiceAccount()
				for _, shard := range []string{shardOne, shardTwo} {
					EventuallyWithOffset(1, func() bool {
						return verifier.Verify(k8sClient, shard, ns)
					}, time.Second*10).Should(BeTrue())
				}

				for _, shard := range []string{shardOne, shardTwo} {
					EventuallyWithOffset(1, func() bool {
						return utils.VerifyStatefulSetReplicas(
							k8sClient, 1, shard, ns)
					}, time.Second*10).Should(BeTrue())
				}
			})

			By("verifying compact annotations", func() {
				EventuallyWithOffset(1, func() error {
					var objs []client.Object
					objs = append(objs, &corev1.ServiceAccount{}, &appsv1.StatefulSet{}, &corev1.Service{})

					expectedAnnotations := map[string]string{
						"compact-meta":                  "annotation",
						"compact-spec":                  "annotation",
						manifests.StorageSizeAnnotation: "1Gi",
					}

					for _, shard := range []string{shardOne, shardTwo} {
						if !utils.VerifyAnnotations(k8sClient, objs, shard, ns, expectedAnnotations) {
							return fmt.Errorf("expected annotation %q not found", expectedAnnotations)
						}
					}
					return nil
				}, time.Minute).Should(Succeed())
			})

			By("setting correct sharding arg on thanos compact", func() {
				EventuallyWithOffset(1, func() bool {
					args := `--selector.relabel-config=
- action: keep
  source_labels: ["tenant_id"]
  regex: someone`
					return utils.VerifyStatefulSetArgs(k8sClient, shardOne, ns, 0, args)
				}, time.Second*10).Should(BeTrue())

				EventuallyWithOffset(1, func() bool {
					args := `--selector.relabel-config=
- action: keep
  source_labels: ["tenant_id"]
  regex: anyone-else`
					return utils.VerifyStatefulSetArgs(k8sClient, shardTwo, ns, 0, args)
				}, time.Second*10).Should(BeTrue())
			})

			By("checking additional container", func() {
				EventuallyWithOffset(1, func() bool {
					statefulSet := &appsv1.StatefulSet{}
					if err := k8sClient.Get(ctx, types.NamespacedName{
						Name:      shardOne,
						Namespace: ns,
					}, statefulSet); err != nil {
						return false
					}

					return len(statefulSet.Spec.Template.Spec.Containers) == 2
				}, time.Second*10).Should(BeTrue())
			})

			By("ensuring old shards are cleaned up", func() {
				resource.Spec.ShardingConfig = nil
				Expect(k8sClient.Update(ctx, resource)).Should(Succeed())
				verifier := utils.Verifier{}.WithStatefulSet().WithService().WithServiceAccount()

				EventuallyWithOffset(1, func() bool {
					for _, shard := range []string{shardOne, shardTwo} {
						if verifier.Verify(k8sClient, shard, ns) {
							return true
						}
					}
					return false
				}, time.Second*10).Should(BeFalse())

				EventuallyWithOffset(1, func() bool {
					name := compact.Options{Options: manifests.Options{Owner: resourceName}}.GetGeneratedResourceName()
					return verifier.Verify(k8sClient, name, ns)
				}, time.Second*10).Should(BeTrue())
			})

			By("validating block worker counts", func() {
				for _, field := range []string{"blockFilesConcurrency", "blockMetaFetchConcurrency"} {
					for _, value := range []int32{0, -1, 1} {
						patch := fmt.Sprintf(`{"spec":{"blockConfig":{"%s":%d}}}`, field, value)
						err := k8sClient.Patch(ctx, resource, client.RawPatch(types.MergePatchType, []byte(patch)))
						if value <= 0 {
							Expect(apierrors.IsInvalid(err)).To(BeTrue(), "expected %s to reject %d, got %v", field, value, err)
							Expect(err.Error()).To(ContainSubstring("spec.blockConfig." + field))
						} else {
							Expect(err).NotTo(HaveOccurred())
						}
					}
				}
			})
		})

		It("should reconcile with custom SecurityContext", func() {

			// Use a different resource name to avoid interference from previous test cleanup
			securityContextResourceName := "test-compact-security-context"
			customFSGroup := int64(2000)
			customRunAsUser := int64(1000)
			customRunAsGroup := int64(1000)

			resource := &monitoringthanosiov1alpha1.ThanosCompact{
				ObjectMeta: metav1.ObjectMeta{
					Name:      securityContextResourceName,
					Namespace: ns,
				},
				Spec: monitoringthanosiov1alpha1.ThanosCompactSpec{
					CommonFields: monitoringthanosiov1alpha1.CommonFields{
						SecurityContext: &corev1.PodSecurityContext{
							FSGroup:    ptr.To(customFSGroup),
							RunAsUser:  ptr.To(customRunAsUser),
							RunAsGroup: ptr.To(customRunAsGroup),
						},
					},
					StorageConfiguration: monitoringthanosiov1alpha1.StorageConfiguration{
						Size: resource.MustParse("1Gi"),
					},
					ObjectStorageConfig: monitoringthanosiov1alpha1.ObjectStorageConfig{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: "thanos-objstore",
						},
						Key: "thanos.yaml",
					},
				},
			}

			By("creating ThanosCompact and verifying SecurityContext is set on StatefulSet pod spec", func() {
				Expect(k8sClient.Create(context.Background(), resource)).Should(Succeed())

				name := compact.Options{Options: manifests.Options{Owner: securityContextResourceName}}.GetGeneratedResourceName()

				EventuallyWithOffset(1, func() bool {
					statefulSet := &appsv1.StatefulSet{}
					if err := k8sClient.Get(ctx, types.NamespacedName{
						Name:      name,
						Namespace: ns,
					}, statefulSet); err != nil {
						return false
					}

					sc := statefulSet.Spec.Template.Spec.SecurityContext
					if sc == nil {
						return false
					}

					return sc.FSGroup != nil && *sc.FSGroup == customFSGroup &&
						sc.RunAsUser != nil && *sc.RunAsUser == customRunAsUser &&
						sc.RunAsGroup != nil && *sc.RunAsGroup == customRunAsGroup
				}, time.Second*30).Should(BeTrue())
			})

			By("cleaning up the SecurityContext test resource", func() {
				Expect(k8sClient.Delete(ctx, resource)).To(Succeed())
			})
		})
	})
})
