package query

import (
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/thanos-community/thanos-operator/internal/pkg/manifests"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"
)

const (
	endpointSDConfigKey  = "endpoints.yaml"
	endpointSDVolumeName = "endpoint-sd-config"
	// endpointSDMountPath sits outside /etc/thanos. A user volume mounted at
	// /etc/thanos (often a read-only ConfigMap) would otherwise contain this
	// mount point, and the runtime cannot create it there.
	endpointSDMountPath = "/etc/thanos-operator/endpoint-sd"
	// endpointSDReloadInterval is how often Thanos rereads the endpoint file.
	// Each poll reads and hashes one small file, so a short interval is cheap.
	// Most of the delay before a new store is used is the kubelet's ConfigMap
	// sync (up to about a minute by default), not this interval. Users can
	// override it with --endpoint.sd-config-reload-interval in additional args.
	endpointSDReloadInterval = "5s"

	endpointSDFileFlag    = "--endpoint.sd-config-file"
	endpointSDContentFlag = "--endpoint.sd-config"
)

// minEndpointSDVersion is the first Thanos release with --endpoint.sd-config-file.
var minEndpointSDVersion = [3]int{0, 38, 0}

var releaseTag = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)`)

type endpointSDConfig struct {
	Endpoints []endpointSDEntry `json:"endpoints"`
}

type endpointSDEntry struct {
	Address string `json:"address"`
	Group   bool   `json:"group,omitempty"`
	Strict  bool   `json:"strict,omitempty"`
}

func (e Endpoint) validType() bool {
	switch e.Type {
	case manifests.RegularLabel, manifests.GroupLabel, manifests.StrictLabel, manifests.GroupStrictLabel:
		return true
	}
	return false
}

// sdEntry assumes Valid() has accepted the endpoint type.
func (e Endpoint) sdEntry() endpointSDEntry {
	switch e.Type {
	case manifests.GroupLabel:
		return endpointSDEntry{
			Address: fmt.Sprintf("dnssrv+_grpc._tcp.%s.%s.svc", e.ServiceName, e.Namespace),
			Group:   true,
		}
	case manifests.StrictLabel:
		// Static host:port. Thanos rejects a dynamic address in strict mode.
		return endpointSDEntry{
			Address: fmt.Sprintf("%s.%s.svc:%d", e.ServiceName, e.Namespace, e.Port),
			Strict:  true,
		}
	case manifests.GroupStrictLabel:
		// Static host:port. Thanos rejects a dynamic address in strict mode.
		return endpointSDEntry{
			Address: fmt.Sprintf("%s.%s.svc:%d", e.ServiceName, e.Namespace, e.Port),
			Group:   true,
			Strict:  true,
		}
	default:
		return endpointSDEntry{
			Address: fmt.Sprintf("dnssrv+_grpc._tcp.%s.%s.svc", e.ServiceName, e.Namespace),
		}
	}
}

// legacyFlag renders the endpoint as a command-line flag, for Thanos releases
// that predate the endpoint file.
func (e Endpoint) legacyFlag() string {
	entry := e.sdEntry()
	switch {
	case entry.Group && entry.Strict:
		return "--endpoint-group-strict=" + entry.Address
	case entry.Group:
		return "--endpoint-group=" + entry.Address
	case entry.Strict:
		return "--endpoint-strict=" + entry.Address
	default:
		return "--endpoint=" + entry.Address
	}
}

func sortedEndpoints(endpoints []Endpoint) []Endpoint {
	sorted := append([]Endpoint(nil), endpoints...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].ServiceName != sorted[j].ServiceName {
			return sorted[i].ServiceName < sorted[j].ServiceName
		}
		if sorted[i].Namespace != sorted[j].Namespace {
			return sorted[i].Namespace < sorted[j].Namespace
		}
		if sorted[i].Type != sorted[j].Type {
			return sorted[i].Type < sorted[j].Type
		}
		return sorted[i].Port < sorted[j].Port
	})
	return sorted
}

func renderEndpointSDConfig(endpoints []Endpoint) string {
	sorted := sortedEndpoints(endpoints)
	entries := make([]endpointSDEntry, 0, len(sorted))
	for _, ep := range sorted {
		entries = append(entries, ep.sdEntry())
	}

	// Marshalling a struct of strings and bools cannot fail.
	out, err := yaml.Marshal(endpointSDConfig{Endpoints: entries})
	if err != nil {
		panic(err)
	}
	return string(out)
}

func newEndpointSDConfigMap(opts Options, objectMetaLabels map[string]string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		TypeMeta: metav1.TypeMeta{
			Kind:       "ConfigMap",
			APIVersion: corev1.SchemeGroupVersion.String(),
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:        opts.GetGeneratedResourceName(),
			Namespace:   opts.Namespace,
			Labels:      objectMetaLabels,
			Annotations: opts.Annotations,
		},
		Data: map[string]string{
			endpointSDConfigKey: renderEndpointSDConfig(opts.Endpoints),
		},
	}
}

// usesEndpointSDFile reports whether the querier image reads endpoints from a
// file. It returns false only for a release tag older than v0.38.0. Tags that
// are not release versions, such as latest, main builds or digests, are taken
// to be recent.
func (opts Options) usesEndpointSDFile() bool {
	m := releaseTag.FindStringSubmatch(imageTag(opts.GetContainerImage()))
	if m == nil {
		return true
	}
	for i, min := range minEndpointSDVersion {
		v, err := strconv.Atoi(m[i+1])
		if err != nil {
			return true
		}
		if v != min {
			return v > min
		}
	}
	return true
}

// imageTag returns the tag of an image reference, or "" when it has none.
func imageTag(image string) string {
	if at := strings.Index(image, "@"); at >= 0 {
		image = image[:at]
	}
	colon := strings.LastIndex(image, ":")
	if colon <= strings.LastIndex(image, "/") {
		return ""
	}
	return image[colon+1:]
}

// pathsOverlap reports whether one path is the other or contains it.
func pathsOverlap(a, b string) bool {
	a, b = path.Clean(a), path.Clean(b)
	if a == b {
		return true
	}
	within := func(child, parent string) bool {
		return strings.HasPrefix(child, strings.TrimSuffix(parent, "/")+"/")
	}
	return within(a, b) || within(b, a)
}

// flagName returns the flag part of an argument such as --flag=value.
func flagName(arg string) string {
	name, _, _ := strings.Cut(arg, "=")
	return strings.TrimSpace(name)
}

func (opts Options) validateEndpointSD() error {
	for _, ep := range opts.Endpoints {
		if !ep.validType() {
			return fmt.Errorf("endpoint %s/%s has unknown type %q", ep.Namespace, ep.ServiceName, ep.Type)
		}
	}
	for _, volume := range opts.Additional.Volumes {
		if volume.Name == endpointSDVolumeName {
			return fmt.Errorf("volume name %q is reserved for the querier endpoint file", endpointSDVolumeName)
		}
	}
	for _, mount := range opts.Additional.VolumeMounts {
		if mount.Name == endpointSDVolumeName {
			return fmt.Errorf("volume mount name %q is reserved for the querier endpoint file", endpointSDVolumeName)
		}
		if pathsOverlap(mount.MountPath, endpointSDMountPath) {
			return fmt.Errorf("volume mount %q at %q overlaps the querier endpoint file mount at %q", mount.Name, mount.MountPath, endpointSDMountPath)
		}
	}
	for _, arg := range opts.Additional.Args {
		// MergeArgs would replace the operator's file flag with the user's, and
		// Thanos refuses to start when both the file and inline flag are set.
		// Either way the discovered stores would be lost.
		switch flagName(arg) {
		case endpointSDFileFlag, endpointSDContentFlag:
			return fmt.Errorf("additional arg %q is not supported: the operator manages the querier endpoint file. Use --endpoint flags to add stores", arg)
		}
	}
	return nil
}
