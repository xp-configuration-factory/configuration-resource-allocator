package main

import (
	"maps"

	"k8s.io/utils/ptr"

	metav1 "dev.upbound.io/models/io/k8s/meta/v1"
	metav1alpha1 "dev.upbound.io/models/io/upbound/dev/meta/v1alpha1"
)

const (
	apiVersion = "example.upbound.io/v1alpha1"

	resourceNameAnnotation = "crossplane.io/composition-resource-name"
)

// An object is a resource, or a part of one, as a plain map: unlike the typed
// models it can carry an expression key.
type object = map[string]any

// A testCase expects a source to compose a pool with wantInventory and to have
// this status, after one render.
type testCase struct {
	name       string
	source     string
	namespace  string
	spec       object
	discovered []object // the query's result

	// The render merges the status of the XR into the result, so what a function
	// drops from it still shows. With earlierStatus, the rest of the status that
	// an earlier reconcile left, the XR has no status. A copy of it in
	// extraResources has it instead: the functions get the copy, the rendered
	// status is exactly what they return, and status.discovered is asserted too.
	earlierStatus object

	observedPool object // nil if no pool is composed yet

	wantInventory []string
	wantDrifted   []string
	wantCondition object // Drifted
}

func (c testCase) build(composition object) metav1alpha1.CompositionTest {
	xr := object{
		"apiVersion": apiVersion,
		"kind":       "AWSResourcePoolSource",
		"metadata":   object{"name": c.source, "namespace": c.namespace},
		"spec":       c.spec,
	}
	spec := &metav1alpha1.CompositionTestSpec{
		Composition:     &composition,
		XrdPath:         ptr.To("apis/awsresourcepoolsource/definition.yaml"),
		TimeoutSeconds:  ptr.To(120),
		Validate:        ptr.To(false),
		Xr:              &xr,
		AssertResources: &[]object{c.wantPool(), c.wantSource()},
	}
	if c.earlierStatus == nil {
		xr["status"] = object{"discovered": c.discovered}
	} else {
		status := maps.Clone(c.earlierStatus)
		status["discovered"] = c.discovered
		observed := maps.Clone(xr)
		observed["status"] = status
		spec.ExtraResources = &[]object{observed}
	}
	if c.observedPool != nil {
		spec.ObservedResources = &[]object{c.observedPool}
	}
	return metav1alpha1.CompositionTest{
		APIVersion: ptr.To(metav1alpha1.CompositionTestAPIVersionmetaDevUpboundIoV1Alpha1),
		Kind:       ptr.To(metav1alpha1.CompositionTestKindCompositionTest),
		Metadata:   &metav1.ObjectMeta{Name: &c.name},
		Spec:       spec,
	}
}

// wantPool is the composed pool. It withholds the drifted items, and has no
// list of them when there are none.
func (c testCase) wantPool() object {
	spec := object{"(sort(keys(@)))": []string{"inventory"}, "inventory": c.wantInventory}
	if len(c.wantDrifted) > 0 {
		spec["(sort(keys(@)))"] = []string{"inventory", "withheld"}
		spec["withheld"] = c.wantDrifted
	}
	return object{
		"apiVersion": apiVersion,
		"kind":       "ResourcePool",
		"metadata": object{
			"name":        c.source,
			"namespace":   c.namespace,
			"annotations": object{resourceNameAnnotation: "pool"},
		},
		"spec": spec,
	}
}

// wantSource is the source: its status, and the pool as all that it composes.
func (c testCase) wantSource() object {
	status := object{
		"inventoryCount":                   len(c.wantInventory),
		"drifted":                          c.wantDrifted,
		"poolRef":                          c.source,
		"(conditions[?type == 'Drifted'])": []object{c.wantCondition},
	}
	if c.earlierStatus != nil {
		status["discovered"] = c.discovered
	}
	return object{
		"apiVersion": apiVersion,
		"kind":       "AWSResourcePoolSource",
		"metadata":   object{"name": c.source, "namespace": c.namespace},
		"spec": object{"crossplane": object{"resourceRefs": []object{
			{"apiVersion": apiVersion, "kind": "ResourcePool", "name": c.source},
		}}},
		"status": status,
	}
}

// observedPool is the composed pool as an earlier reconcile left it, with its
// grants by <namespace>/<name> of the request.
func observedPool(name, namespace string, inventory []string, allocations map[string]string) object {
	return object{
		"apiVersion": apiVersion,
		"kind":       "ResourcePool",
		"metadata": object{
			"name":        name,
			"namespace":   namespace,
			"annotations": object{resourceNameAnnotation: "pool"},
		},
		"spec":   object{"inventory": inventory},
		"status": object{"allocations": allocations},
	}
}
