package main

import (
	"encoding/json"

	"github.com/crossplane/function-sdk-go/errors"
	fnv1 "github.com/crossplane/function-sdk-go/proto/v1"
	"github.com/crossplane/function-sdk-go/resource"
)

// A component builds the resources of one part of the composition. It depends
// only on the input, never on another component or on the order they run in.
type component interface {
	// Validate checks the parameters only this component cares about. Every
	// component's runs before anything is built.
	Validate(in *input) error
	Build(in *input) (built, error)
}

// noValidate is embedded by a component that has nothing to validate.
type noValidate struct{}

func (noValidate) Validate(*input) error { return nil }

// built is what a component contributes.
type built struct {
	resources map[resource.Name]*resource.DesiredComposed
	edges     []usageEdge
	messages  []string // what a resource that isn't composed yet waits for
}

// A usageEdge asks for By to be deleted before Of.
type usageEdge struct{ Of, By resource.Name }

// A decorator applies a rule to the whole desired set, once every component
// has built its resources.
type decorator func(in *input, desired map[resource.Name]*resource.DesiredComposed, edges []usageEdge) error

// defaultComponents is empty: a request composes nothing.
func defaultComponents() []component { return nil }

// defaultDecorators is empty: a request composes nothing.
func defaultDecorators() []decorator { return nil }

// output is the result of a run: the composed resources, the XR's status by
// field path, its conditions, the resources that Crossplane is to look up, and
// messages for the user.
type output struct {
	resources  map[resource.Name]*resource.DesiredComposed
	status     map[string]any
	conditions []*fnv1.Condition
	lookups    map[string]*fnv1.ResourceSelector
	messages   []string
}

func compose(in *input, components []component, decorators []decorator) (*output, error) {
	var invalid []error
	for _, c := range components {
		invalid = append(invalid, c.Validate(in))
	}
	if err := errors.Join(invalid...); err != nil {
		return nil, err
	}

	out := &output{resources: map[resource.Name]*resource.DesiredComposed{}, lookups: in.lookups}
	var edges []usageEdge
	for _, c := range components {
		b, err := c.Build(in)
		if err != nil {
			return nil, err
		}
		for name, r := range b.resources {
			if _, ok := out.resources[name]; ok {
				return nil, errors.Errorf("more than one component builds the resource %s", name)
			}
			out.resources[name] = r
		}
		edges = append(edges, b.edges...)
		out.messages = append(out.messages, b.messages...)
	}
	for _, d := range decorators {
		if err := d(in, out.resources, edges); err != nil {
			return nil, err
		}
	}
	out.status = statusOf(in)
	out.conditions = []*fnv1.Condition{grantedCondition(in)}
	out.messages = append(out.messages, summary(in))
	return out, nil
}

func convertViaJSON(to, from any) error {
	bs, err := json.Marshal(from)
	if err != nil {
		return err
	}
	return json.Unmarshal(bs, to)
}
