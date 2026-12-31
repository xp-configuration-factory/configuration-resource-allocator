package main

import (
	"maps"

	"k8s.io/utils/ptr"

	metav1 "dev.upbound.io/models/io/k8s/meta/v1"
	metav1alpha1 "dev.upbound.io/models/io/upbound/dev/meta/v1alpha1"
)

const (
	apiVersion = "example.upbound.io/v1alpha1"

	defaultPool      = "subnet-pool"
	defaultNamespace = "team-a"
)

// An object is a resource, or a part of one, as a plain map: unlike the typed
// models it can carry an expression key.
type object = map[string]any

// A testCase expects a pool to have the ledger want after one render.
type testCase struct {
	name      string
	xrPath    string   // of a pool in a file; if empty, the pool is made from inventory
	inventory []string // of the pool, without xrPath
	withheld  []string // of the pool, without xrPath; if nil, the pool has none
	pool      string   // defaultPool if empty; with xrPath, the name in the file
	namespace string   // defaultNamespace if empty; with xrPath, the one in the file

	// observedAllocations is the ledger of an earlier reconcile, for a case
	// without xrPath. The pool with that status goes into extraResources, where
	// it replaces the XR as the function's input. In the XR itself the status
	// would also be merged into the rendered one, and would hide a grant that the
	// function drops.
	observedAllocations map[string]string

	requests []object
	want     ledger
}

// A ledger is the status of a pool.
type ledger struct {
	allocations    map[string]string // by <namespace>/<name> of the request
	available      []string
	total          int
	used           int
	availableCount int
	pending        int
	exhausted      object // the condition
}

func (c testCase) build() metav1alpha1.CompositionTest {
	if c.pool == "" {
		c.pool = defaultPool
	}
	if c.namespace == "" {
		c.namespace = defaultNamespace
	}
	extraResources := append([]object{}, c.requests...)
	spec := &metav1alpha1.CompositionTestSpec{
		CompositionPath: ptr.To("apis/resourcepool/composition.yaml"),
		XrdPath:         ptr.To("apis/resourcepool/definition.yaml"),
		TimeoutSeconds:  ptr.To(120),
		Validate:        ptr.To(false),
		AssertResources: &[]object{c.wantPool()},
	}
	if c.xrPath != "" {
		spec.XrPath = &c.xrPath
	} else {
		xr := object{
			"apiVersion": apiVersion,
			"kind":       "ResourcePool",
			"metadata":   object{"name": c.pool, "namespace": c.namespace},
			"spec":       object{"inventory": c.inventory},
		}
		if c.withheld != nil {
			xr["spec"].(object)["withheld"] = c.withheld
		}
		spec.Xr = &xr
		if c.observedAllocations != nil {
			observed := maps.Clone(xr)
			observed["status"] = object{"allocations": c.observedAllocations}
			extraResources = append(extraResources, observed)
		}
	}
	spec.ExtraResources = &extraResources
	return metav1alpha1.CompositionTest{
		APIVersion: ptr.To(metav1alpha1.CompositionTestAPIVersionmetaDevUpboundIoV1Alpha1),
		Kind:       ptr.To(metav1alpha1.CompositionTestKindCompositionTest),
		Metadata:   &metav1.ObjectMeta{Name: &c.name},
		Spec:       spec,
	}
}

// wantPool is the pool with its whole status.
func (c testCase) wantPool() object {
	return object{
		"apiVersion": apiVersion,
		"kind":       "ResourcePool",
		"metadata":   object{"name": c.pool, "namespace": c.namespace},
		"status": object{
			// Maps match as subsets: the number of keys is what makes a surplus
			// grant or status field fail.
			"(sort(keys(@)))": []string{
				"allocations",
				"available",
				"availableCount",
				"conditions",
				"pending",
				"total",
				"used",
			},
			"allocations":                 c.want.allocations,
			"(length(keys(allocations)))": len(c.want.allocations),
			"available":                   c.want.available,
			"total":                       c.want.total,
			"used":                        c.want.used,
			"availableCount":              c.want.availableCount,
			"pending":                     c.want.pending,
			"(conditions[?type == 'Exhausted'])": []object{
				c.want.exhausted,
			},
		},
	}
}

func noCapacity(message string) object {
	return object{
		"type":    "Exhausted",
		"status":  "True",
		"reason":  "NoCapacity",
		"message": message,
	}
}

func capacityAvailable(message string) object {
	return object{
		"type":    "Exhausted",
		"status":  "False",
		"reason":  "CapacityAvailable",
		"message": message,
	}
}

// request is a ResourceRequest for the default pool, in its namespace.
func request(name, created string) object {
	return requestFor(defaultPool, defaultNamespace, name, created)
}

func requestFor(pool, namespace, name, created string) object {
	return object{
		"apiVersion": apiVersion,
		"kind":       "ResourceRequest",
		"metadata": object{
			"name":              name,
			"namespace":         namespace,
			"creationTimestamp": created,
			"labels":            object{"poolRef": pool},
		},
		"spec": object{},
	}
}
