package main

import (
	"k8s.io/utils/ptr"

	"github.com/crossplane/function-sdk-go/resource"

	metav1 "dev.upbound.io/models/io/k8s/meta/v1"
	examplev1alpha1 "dev.upbound.io/models/io/upbound/example/v1alpha1"
)

// keyPool must not change. Under another name Crossplane deletes the pool and
// makes a new one, and the only record of who has which item is lost with it.
const keyPool resource.Name = "pool"

// pool builds the ResourcePool, which has the name of its source.
type pool struct{ noValidate }

func (pool) Build(in *input) (built, error) {
	resources, err := toComposedResources(map[resource.Name]any{
		keyPool: &examplev1alpha1.ResourcePool{
			APIVersion: ptr.To(examplev1alpha1.ResourcePoolAPIVersionexampleUpboundIoV1Alpha1),
			Kind:       ptr.To(examplev1alpha1.ResourcePoolKindResourcePool),
			Metadata:   &metav1.ObjectMeta{Name: &in.name, Namespace: &in.namespace},
			// Also when it is empty: the pool's API requires the field.
			Spec: &examplev1alpha1.ResourcePoolSpec{Inventory: &in.inventory.items},
		},
	})
	return built{resources: resources}, err
}
