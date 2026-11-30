package controller

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/thanos-community/thanos-operator/api/v1alpha1"
)

func TestBuildRulerRejectsInvalidModeBeforeAccessingResources(t *testing.T) {
	stateful := &v1alpha1.StatefulSpec{}
	stateless := &v1alpha1.StatelessSpec{}
	for _, tc := range []struct {
		name string
		mode v1alpha1.RulerMode
	}{
		{name: "both branches for Stateful", mode: v1alpha1.RulerMode{Type: "Stateful", Stateful: stateful, Stateless: stateless}},
		{name: "both branches for Stateless", mode: v1alpha1.RulerMode{Type: "Stateless", Stateful: stateful, Stateless: stateless}},
		{name: "missing stateful config", mode: v1alpha1.RulerMode{Type: "Stateful"}},
		{name: "missing stateless config", mode: v1alpha1.RulerMode{Type: "Stateless"}},
		{name: "mismatched stateful config", mode: v1alpha1.RulerMode{Type: "Stateless", Stateful: stateful}},
		{name: "mismatched stateless config", mode: v1alpha1.RulerMode{Type: "Stateful", Stateless: stateless}},
		{name: "unknown type", mode: v1alpha1.RulerMode{Type: "Other"}},
		{name: "missing type", mode: v1alpha1.RulerMode{Stateful: stateful}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ruler := v1alpha1.ThanosRuler{Spec: v1alpha1.ThanosRulerSpec{RulerMode: tc.mode}}
			reconciler := &ThanosRulerReconciler{}
			options, derivedConfigMaps, err := reconciler.buildRuler(context.Background(), ruler)
			require.ErrorContains(t, err, "rulerMode")
			require.Nil(t, options)
			require.Nil(t, derivedConfigMaps)
		})
	}
}
