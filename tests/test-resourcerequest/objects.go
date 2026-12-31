package main

import (
	"maps"
	"slices"

	"k8s.io/utils/ptr"

	metav1 "dev.upbound.io/models/io/k8s/meta/v1"
	metav1alpha1 "dev.upbound.io/models/io/upbound/dev/meta/v1alpha1"
)

const apiVersion = "example.upbound.io/v1alpha1"

// An object is a resource, or a part of one, as a plain map: unlike the typed
// models it can carry an expression key.
type object = map[string]any

// A testCase is one render of a request next to these pools.
type testCase struct {
	name        string
	request     string
	namespace   string
	labels      map[string]string
	pools       []object
	wantStatus  object // the request's whole status, but for the conditions
	wantGranted object // the condition
}

func (c testCase) build() metav1alpha1.CompositionTest {
	return metav1alpha1.CompositionTest{
		APIVersion: ptr.To(metav1alpha1.CompositionTestAPIVersionmetaDevUpboundIoV1Alpha1),
		Kind:       ptr.To(metav1alpha1.CompositionTestKindCompositionTest),
		Metadata:   &metav1.ObjectMeta{Name: &c.name},
		Spec: &metav1alpha1.CompositionTestSpec{
			CompositionPath: ptr.To("apis/resourcerequest/composition.yaml"),
			XrdPath:         ptr.To("apis/resourcerequest/definition.yaml"),
			TimeoutSeconds:  ptr.To(120),
			Validate:        ptr.To(false),
			Xr: &object{
				"apiVersion": apiVersion,
				"kind":       "ResourceRequest",
				"metadata":   object{"name": c.request, "namespace": c.namespace, "labels": c.labels},
				"spec":       object{},
			},
			ExtraResources:  &c.pools,
			AssertResources: &[]object{c.wantRequest()},
		},
	}
}

// wantRequest is the request with its whole status: a request that waits has no
// status.granted at all, which is what other compositions read.
func (c testCase) wantRequest() object {
	keys := slices.AppendSeq([]string{"conditions"}, maps.Keys(c.wantStatus))
	slices.Sort(keys)
	status := object{
		"(sort(keys(@)))":                  keys,
		"(conditions[?type == 'Granted'])": []object{c.wantGranted},
		// Ready says that the request is processed, not that it has an item: it
		// is True in every case.
		"(conditions[?type == 'Ready'].status)": []string{"True"},
	}
	maps.Copy(status, c.wantStatus)
	return object{
		"apiVersion": apiVersion,
		"kind":       "ResourceRequest",
		"metadata":   object{"name": c.request, "namespace": c.namespace},
		"status":     status,
	}
}

// pool is a ResourcePool with these grants, by <namespace>/<name> of the request.
func pool(name, namespace string, allocations map[string]string) object {
	return object{
		"apiVersion": apiVersion,
		"kind":       "ResourcePool",
		"metadata":   object{"name": name, "namespace": namespace},
		"status":     object{"allocations": allocations},
	}
}
