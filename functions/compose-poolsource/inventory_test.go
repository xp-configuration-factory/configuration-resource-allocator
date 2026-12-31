package main

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

// entry is a resource as the query returns it.
func entry(identifier string, properties map[string]any) any {
	return map[string]any{"identifier": identifier, "properties": properties}
}

func TestBuildInventory(t *testing.T) {
	cases := map[string]struct {
		itemField  string // identifier when empty
		discovered []any
		granted    map[string]string
		want       inventory
	}{
		"NothingDiscovered": {
			discovered: []any{},
			granted:    map[string]string{},
			want:       inventory{items: []string{}, drifted: []string{}},
		},
		"NilInputs": {
			want: inventory{items: []string{}, drifted: []string{}},
		},
		"Identifier": {
			discovered: []any{entry("vpc-b", nil), entry("vpc-a", nil)},
			want:       inventory{items: []string{"vpc-b", "vpc-a"}, drifted: []string{}},
		},
		"DuplicatesCountOnce": {
			discovered: []any{entry("vpc-b", nil), entry("vpc-a", nil), entry("vpc-b", nil)},
			want:       inventory{items: []string{"vpc-b", "vpc-a"}, drifted: []string{}},
		},
		"PropertyPath": {
			itemField: "properties.CidrBlock",
			discovered: []any{
				entry("vpc-a", map[string]any{"CidrBlock": "10.0.0.0/16"}),
				entry("vpc-b", map[string]any{"CidrBlock": "10.1.0.0/16"}),
			},
			want: inventory{items: []string{"10.0.0.0/16", "10.1.0.0/16"}, drifted: []string{}},
		},
		"PathMatchesNothing": {
			itemField:  "properties.Nope",
			discovered: []any{entry("vpc-a", map[string]any{"CidrBlock": "10.0.0.0/16"})},
			want:       inventory{items: []string{}, drifted: []string{}},
		},
		// The path leads through objects only, never into a list.
		"UnusableEntries": {
			discovered: []any{
				entry("vpc-a", nil),
				map[string]any{"properties": map[string]any{"VpcId": "x"}},
				"not-an-object",
				nil,
				entry("", nil),
				map[string]any{"identifier": int64(123)},
				map[string]any{"identifier": nil},
				map[string]any{"identifier": []any{"vpc-b"}},
			},
			want: inventory{items: []string{"vpc-a"}, drifted: []string{}},
		},
		"UnusableParents": {
			itemField: "properties.CidrBlock",
			discovered: []any{
				map[string]any{"identifier": "no-properties"},
				map[string]any{"properties": nil},
				map[string]any{"properties": "CidrBlock"},
				map[string]any{"properties": []any{map[string]any{"CidrBlock": "10.9.0.0/16"}}},
				entry("vpc-a", map[string]any{"CidrBlock": "10.0.0.0/16"}),
			},
			want: inventory{items: []string{"10.0.0.0/16"}, drifted: []string{}},
		},
		"GrantedItemIsKept": {
			discovered: []any{entry("vpc-a", nil), entry("vpc-c", nil)},
			granted:    map[string]string{"default/req1": "vpc-b"},
			want:       inventory{items: []string{"vpc-a", "vpc-c", "vpc-b"}, drifted: []string{"vpc-b"}},
		},
		"GrantedAndDiscoveredIsNoDrift": {
			discovered: []any{entry("vpc-a", nil), entry("vpc-b", nil)},
			granted:    map[string]string{"default/req1": "vpc-a"},
			want:       inventory{items: []string{"vpc-a", "vpc-b"}, drifted: []string{}},
		},
		// As GrantedItemIsKept, once the request is gone.
		"ReleasedItemLeaves": {
			discovered: []any{entry("vpc-a", nil), entry("vpc-c", nil)},
			granted:    map[string]string{},
			want:       inventory{items: []string{"vpc-a", "vpc-c"}, drifted: []string{}},
		},
		"DriftedItemsCountOnce": {
			discovered: []any{entry("vpc-a", nil)},
			granted:    map[string]string{"default/r1": "vpc-x", "default/r2": "vpc-x", "default/r3": "vpc-y"},
			want:       inventory{items: []string{"vpc-a", "vpc-x", "vpc-y"}, drifted: []string{"vpc-x", "vpc-y"}},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			in := &input{itemField: tc.itemField, discovered: tc.discovered, granted: tc.granted}
			if in.itemField == "" {
				in.itemField = "identifier"
			}
			if diff := cmp.Diff(tc.want, buildInventory(in), cmp.AllowUnexported(inventory{})); diff != "" {
				t.Errorf("inventory (-want +got):\n%s", diff)
			}
		})
	}
}

// Go goes through a map in another order each time. Several drifted items come
// in the order of their requests all the same, or the pool would change without a
// reason.
func TestDriftedItemsAlwaysInTheSameOrder(t *testing.T) {
	in := &input{itemField: "identifier", granted: map[string]string{
		"team-a/r1": "vpc-z", "team-a/r2": "vpc-x", "team-a/r3": "vpc-y", "team-b/r1": "vpc-w", "team-b/r2": "vpc-x",
	}}
	want := []string{"vpc-z", "vpc-x", "vpc-y", "vpc-w"}
	for range 100 {
		got := buildInventory(in)
		if diff := cmp.Diff(want, got.drifted); diff != "" {
			t.Fatalf("drifted (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(want, got.items); diff != "" {
			t.Fatalf("items (-want +got):\n%s", diff)
		}
	}
}
