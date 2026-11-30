package pause

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/thanos-community/thanos-operator/internal/pkg/featuregate"
	"github.com/thanos-community/thanos-operator/test/integration/suite"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

// This suite checks pause and resume across all five controllers.
// Pause status acknowledges skipped spec changes; resume must clear it and apply them.
// All feature gates remain disabled.

var (
	k8sClient client.Client
	env       *suite.Env
	ctx       context.Context
	cancel    context.CancelFunc
)

func TestPause(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Pause Suite")
}

var _ = BeforeSuite(func() {
	// Enable status conditions so specs can watch Status.Paused as the signal
	// that a paused reconcile ran.
	env, ctx, cancel = suite.Setup(featuregate.Config{}, suite.WithConditionUpdates())
	k8sClient = env.Client
	Expect(k8sClient).NotTo(BeNil())
})

var _ = AfterSuite(func() {
	cancel()
	Expect(env.Stop()).To(Succeed())
})
