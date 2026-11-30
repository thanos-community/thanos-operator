/*
Copyright 2026.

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

package ruler

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	monitoringthanosiov1alpha1 "github.com/thanos-community/thanos-operator/api/v1alpha1"
	"github.com/thanos-community/thanos-operator/internal/controller"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var _ = Describe("Ruler tenancy defaults", func() {
	DescribeTable("defaults fields on create and update",
		func(input, expected *monitoringthanosiov1alpha1.RuleTenancyConfig) {
			namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "ruler-tenancy-defaults-"}}
			Expect(k8sClient.Create(ctx, namespace)).To(Succeed())

			ruler := &monitoringthanosiov1alpha1.ThanosRuler{
				ObjectMeta: metav1.ObjectMeta{Name: "tenancy-defaults", Namespace: namespace.Name},
				Spec: monitoringthanosiov1alpha1.ThanosRulerSpec{
					Paused:   ptr.To(true),
					Replicas: 1,
					StorageConfiguration: monitoringthanosiov1alpha1.StorageConfiguration{
						Size: resource.MustParse("1Gi"),
					},
					RulerMode: monitoringthanosiov1alpha1.RulerMode{
						Type: "Stateful",
						Stateful: &monitoringthanosiov1alpha1.StatefulSpec{
							ObjectStorageConfig: monitoringthanosiov1alpha1.ObjectStorageConfig{
								LocalObjectReference: corev1.LocalObjectReference{Name: "unused-object-storage"},
								Key:                  "config.yaml",
							},
						},
					},
					RuleConfigSelector: metav1.LabelSelector{MatchLabels: controller.DefaultRuleLabels},
					AlertmanagerURL:    "http://alertmanager.example.com:9093",
					RuleTenancyConfig:  input.DeepCopy(),
				},
			}
			key := client.ObjectKeyFromObject(ruler)
			verify := func(want *monitoringthanosiov1alpha1.RuleTenancyConfig) {
				Expect(k8sClient.Get(ctx, key, ruler)).To(Succeed())
				if want == nil {
					Expect(ruler.Spec.RuleTenancyConfig).To(BeNil())
					return
				}
				Expect(ruler.Spec.RuleTenancyConfig).To(Equal(want))
			}

			By("defaulting the configuration on create")
			Expect(k8sClient.Create(ctx, ruler)).To(Succeed())
			verify(expected)

			By("preserving explicit overrides on update")
			override := &monitoringthanosiov1alpha1.RuleTenancyConfig{
				EnforcedTenantIdentifier: ptr.To("custom_tenant"),
				TenantSpecifierLabel:     ptr.To("example.com/custom-tenant"),
			}
			ruler.Spec.RuleTenancyConfig = override.DeepCopy()
			Expect(k8sClient.Update(ctx, ruler)).To(Succeed())
			verify(override)

			By("defaulting replacement configurations and preserving an omitted parent")
			ruler.Spec.RuleTenancyConfig = input.DeepCopy()
			Expect(k8sClient.Update(ctx, ruler)).To(Succeed())
			verify(expected)
		},
		Entry("leaves tenancy disabled when the configuration is omitted", nil, nil),
		Entry("applies both documented defaults to an empty configuration",
			&monitoringthanosiov1alpha1.RuleTenancyConfig{},
			&monitoringthanosiov1alpha1.RuleTenancyConfig{
				EnforcedTenantIdentifier: ptr.To("tenant_id"),
				TenantSpecifierLabel:     ptr.To("operator.thanos.io/tenant"),
			}),
		Entry("preserves an explicit tenant identifier",
			&monitoringthanosiov1alpha1.RuleTenancyConfig{EnforcedTenantIdentifier: ptr.To("tenant")},
			&monitoringthanosiov1alpha1.RuleTenancyConfig{
				EnforcedTenantIdentifier: ptr.To("tenant"),
				TenantSpecifierLabel:     ptr.To("operator.thanos.io/tenant"),
			}),
		Entry("preserves an explicit source label",
			&monitoringthanosiov1alpha1.RuleTenancyConfig{TenantSpecifierLabel: ptr.To("example.com/tenant")},
			&monitoringthanosiov1alpha1.RuleTenancyConfig{
				EnforcedTenantIdentifier: ptr.To("tenant_id"),
				TenantSpecifierLabel:     ptr.To("example.com/tenant"),
			}),
		Entry("preserves both explicit values",
			&monitoringthanosiov1alpha1.RuleTenancyConfig{
				EnforcedTenantIdentifier: ptr.To("tenant"),
				TenantSpecifierLabel:     ptr.To("example.com/tenant"),
			},
			&monitoringthanosiov1alpha1.RuleTenancyConfig{
				EnforcedTenantIdentifier: ptr.To("tenant"),
				TenantSpecifierLabel:     ptr.To("example.com/tenant"),
			}),
	)
})
