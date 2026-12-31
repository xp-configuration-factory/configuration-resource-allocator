// Package main generates the E2ETest for ResourcePool and ResourceRequest:
// apply a pool with two items and two requests, wait until each request has its
// item, delete everything. The APIs compose no managed resource, so the test
// needs no provider, no credentials and no cloud.
//
// AWSResourcePoolSource isn't tested here: its query needs static AWS keys in
// the Secret crossplane-system/aws-creds, and a test holds no credentials. The
// composition tests render the source with a query result that is given.
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"k8s.io/utils/ptr"
	"sigs.k8s.io/yaml"

	metav1 "dev.upbound.io/models/io/k8s/meta/v1"
	metav1alpha1 "dev.upbound.io/models/io/upbound/dev/meta/v1alpha1"
	examplev1alpha1 "dev.upbound.io/models/io/upbound/example/v1alpha1"
)

const (
	namespace = "default"
	poolName  = "configuration-resource-allocator"
)

func main() {
	test := metav1alpha1.E2ETest{
		APIVersion: ptr.To(metav1alpha1.E2ETestAPIVersionmetaDevUpboundIoV1Alpha1),
		Kind:       ptr.To(metav1alpha1.E2ETestKindE2ETest),
		Metadata:   &metav1.ObjectMeta{Name: ptr.To("resourcerequest")},
		Spec: &metav1alpha1.E2ETestSpec{
			Crossplane: &metav1alpha1.E2ETestSpecCrossplane{
				AutoUpgrade: &metav1alpha1.E2ETestSpecCrossplaneAutoUpgrade{
					Channel: ptr.To(metav1alpha1.E2ETestSpecCrossplaneAutoUpgradeChannelNone),
				},
				State:   ptr.To(metav1alpha1.E2ETestSpecCrossplaneStateRunning),
				Version: ptr.To("2.5.0-up.2"),
			},
			// Granted is what tests the allocation: a request that waits for an
			// item is Ready as well, so Ready alone would pass on a pool that
			// grants nothing.
			DefaultConditions: &[]string{"Ready", "Granted"},
			Manifests: &[]metav1alpha1.E2ETestSpecManifestsItem{
				toMap(request(poolName + "-1")),
				toMap(request(poolName + "-2")),
			},
			// The conditions are checked on every manifest. A pool has no
			// condition Granted, so it is an extra resource.
			ExtraResources:        &[]metav1alpha1.E2ETestSpecExtraResourcesItem{toMap(pool())},
			SkipDelete:            ptr.To(false),
			SetupTimeoutSeconds:   ptr.To(600),
			TimeoutSeconds:        ptr.To(1800),
			CleanupTimeoutSeconds: ptr.To(600),
		},
	}
	out, err := yaml.Marshal(map[string]any{"items": []any{test}})
	if err != nil {
		fmt.Fprintf(os.Stderr, "encoding YAML: %v\n", err)
		os.Exit(1)
	}
	fmt.Print(string(out))
}

// pool has exactly as many items as there are requests, so both requests are
// granted only if each gets an item of its own.
func pool() examplev1alpha1.ResourcePool {
	return examplev1alpha1.ResourcePool{
		APIVersion: ptr.To(examplev1alpha1.ResourcePoolAPIVersionexampleUpboundIoV1Alpha1),
		Kind:       ptr.To(examplev1alpha1.ResourcePoolKindResourcePool),
		Metadata: &metav1.ObjectMeta{
			Name:      ptr.To(poolName),
			Namespace: ptr.To(namespace),
		},
		Spec: &examplev1alpha1.ResourcePoolSpec{Inventory: &[]string{"item-1", "item-2"}},
	}
}

// request asks the pool for one item. The label poolRef names the pool; the
// spec is empty.
func request(name string) examplev1alpha1.ResourceRequest {
	return examplev1alpha1.ResourceRequest{
		APIVersion: ptr.To(examplev1alpha1.ResourceRequestAPIVersionexampleUpboundIoV1Alpha1),
		Kind:       ptr.To(examplev1alpha1.ResourceRequestKindResourceRequest),
		Metadata: &metav1.ObjectMeta{
			Name:      ptr.To(name),
			Namespace: ptr.To(namespace),
			Labels:    &map[string]string{"poolRef": poolName},
		},
		Spec: &examplev1alpha1.ResourceRequestSpec{},
	}
}

func toMap(model any) map[string]any {
	var out map[string]any
	bs, err := json.Marshal(model)
	if err == nil {
		err = json.Unmarshal(bs, &out)
	}
	if err != nil {
		panic(fmt.Sprintf("converting %T: %v", model, err))
	}
	return out
}
