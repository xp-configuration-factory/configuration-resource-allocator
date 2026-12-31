// Package main generates the composition tests for AWSResourcePoolSource. Every
// case is one render of a source with the query's result already in its status,
// and pins the pool that the source composes and the source's own status.
package main

import (
	"fmt"
	"os"

	"sigs.k8s.io/yaml"

	metav1alpha1 "dev.upbound.io/models/io/upbound/dev/meta/v1alpha1"
)

func main() {
	composition, err := offlineComposition()
	if err != nil {
		fmt.Fprintf(os.Stderr, "preparing the composition: %v\n", err)
		os.Exit(1)
	}
	var tests []metav1alpha1.CompositionTest
	for _, c := range []testCase{
		inSync(),
		discovered(),
		itemField(),
		unusableEntries(),
		drifted(),
		grantedInSync(),
	} {
		tests = append(tests, c.build(composition))
	}
	out, err := yaml.Marshal(map[string]any{"items": tests})
	if err != nil {
		fmt.Fprintf(os.Stderr, "encoding YAML: %v\n", err)
		os.Exit(1)
	}
	fmt.Print(string(out))
}

// inSync: without itemField the identifiers are the items, in the order of the
// query.
func inSync() testCase {
	return testCase{
		name:      "test-awsresourcepoolsource-in-sync",
		source:    "account-vpcs",
		namespace: "default",
		spec:      object{"region": "us-west-1", "parameters": object{"typeName": "AWS::EC2::VPC"}},
		discovered: []object{
			{"identifier": "vpc-0d3e4f", "properties": object{"CidrBlock": "10.1.0.0/16"}},
			{"identifier": "vpc-0a1b2c", "properties": object{"CidrBlock": "10.0.0.0/16"}},
		},
		wantInventory: []string{"vpc-0d3e4f", "vpc-0a1b2c"},
		wantDrifted:   []string{},
		wantCondition: object{
			"type":    "Drifted",
			"status":  "False",
			"reason":  "InSync",
			"message": "2 item(s) discovered; inventory matches the query",
		},
	}
}

// discovered: the result of the query stays in the status as it is, next to what
// the source adds. Its own fields and its condition are new, whatever they were
// before.
func discovered() testCase {
	return testCase{
		name:      "test-awsresourcepoolsource-discovered",
		source:    "shared-vpcs",
		namespace: "team-b",
		spec:      object{"region": "eu-west-1", "parameters": object{"typeName": "AWS::EC2::VPC"}},
		discovered: []object{
			{
				"identifier": "vpc-0c7d8e",
				"properties": object{
					"CidrBlock":        "10.2.0.0/16",
					"EnableDnsSupport": true,
					"Tags":             []object{{"Key": "pool", "Value": "shared"}},
				},
			},
			{"identifier": "vpc-0f9a0b", "properties": object{"CidrBlock": "10.3.0.0/16"}},
			{"identifier": "without-properties"},
		},
		earlierStatus: object{
			"inventoryCount": 1,
			"drifted":        []string{"vpc-0a1b2c"},
			"poolRef":        "another-pool",
			"conditions": []object{{
				"type":               "Drifted",
				"status":             "True",
				"reason":             "OrphanedGrants",
				"message":            "1 granted item(s) no longer returned by the query, retained in inventory: ['vpc-0a1b2c']",
				"lastTransitionTime": "2026-01-01T00:00:00Z",
			}},
		},
		wantInventory: []string{"vpc-0c7d8e", "vpc-0f9a0b", "without-properties"},
		wantDrifted:   []string{},
		wantCondition: object{
			"type":    "Drifted",
			"status":  "False",
			"reason":  "InSync",
			"message": "3 item(s) discovered; inventory matches the query",
		},
	}
}

func itemField() testCase {
	return testCase{
		name:      "test-awsresourcepoolsource-item-field",
		source:    "subnet-cidrs",
		namespace: "team-a",
		spec: object{
			"region":     "eu-central-1",
			"parameters": object{"typeName": "AWS::EC2::Subnet", "hydrate": "true"},
			"itemField":  "properties.CidrBlock",
		},
		discovered: []object{
			{"identifier": "subnet-1", "properties": object{"CidrBlock": "10.0.2.0/24"}},
			{"identifier": "subnet-2", "properties": object{"CidrBlock": "10.0.1.0/24"}},
			{"identifier": "subnet-3", "properties": object{"CidrBlock": "10.0.3.0/24"}},
		},
		wantInventory: []string{"10.0.2.0/24", "10.0.1.0/24", "10.0.3.0/24"},
		wantDrifted:   []string{},
		wantCondition: object{
			"type":    "Drifted",
			"status":  "False",
			"reason":  "InSync",
			"message": "3 item(s) discovered; inventory matches the query",
		},
	}
}

// unusableEntries: what has no usable value in the item field is left out, and a
// value that several entries have counts once.
func unusableEntries() testCase {
	return testCase{
		name:      "test-awsresourcepoolsource-unusable-entries",
		source:    "subnet-cidrs",
		namespace: "team-a",
		spec:      object{"region": "eu-central-1", "itemField": "properties.CidrBlock"},
		discovered: []object{
			{"identifier": "subnet-1", "properties": object{"CidrBlock": "10.0.2.0/24"}},
			{"identifier": "without-the-field", "properties": object{"VpcId": "vpc-1"}},
			{"identifier": "without-properties"},
			{"identifier": "properties-not-a-map", "properties": "CidrBlock"},
			{"identifier": "empty", "properties": object{"CidrBlock": ""}},
			{"identifier": "a-number", "properties": object{"CidrBlock": 10}},
			{"identifier": "a-list", "properties": object{"CidrBlock": []string{"10.0.9.0/24"}}},
			{"identifier": "subnet-2", "properties": object{"CidrBlock": "10.0.1.0/24"}},
			{"identifier": "duplicate", "properties": object{"CidrBlock": "10.0.2.0/24"}},
		},
		wantInventory: []string{"10.0.2.0/24", "10.0.1.0/24"},
		wantDrifted:   []string{},
		wantCondition: object{
			"type":    "Drifted",
			"status":  "False",
			"reason":  "InSync",
			"message": "2 item(s) discovered; inventory matches the query",
		},
	}
}

// In the two cases with an observed pool the query's result stays in the XR: with
// a copy of the XR in extraResources the pool would silently not be observed.

// drifted: vpc-0a1b2c is granted, and the query doesn't return it any more. The
// pool keeps it for its request, and is told not to grant it again.
func drifted() testCase {
	return testCase{
		name:       "test-awsresourcepoolsource-drifted",
		source:     "account-vpcs",
		namespace:  "default",
		spec:       object{"region": "us-west-1"},
		discovered: []object{{"identifier": "vpc-0d3e4f"}, {"identifier": "vpc-0b5c6d"}},
		observedPool: observedPool("account-vpcs", "default",
			[]string{"vpc-0a1b2c", "vpc-0d3e4f"},
			map[string]string{"default/team-a-req": "vpc-0a1b2c"}),
		wantInventory: []string{"vpc-0d3e4f", "vpc-0b5c6d", "vpc-0a1b2c"},
		wantDrifted:   []string{"vpc-0a1b2c"},
		wantCondition: object{
			"type":    "Drifted",
			"status":  "True",
			"reason":  "OrphanedGrants",
			"message": "1 granted item(s) no longer returned by the query, retained in inventory: ['vpc-0a1b2c']",
		},
	}
}

// grantedInSync: vpc-0a1b2c is granted and the query returns it. vpc-0d3e4f has
// gone from the query without a grant, so it leaves the inventory and is no
// drift.
func grantedInSync() testCase {
	return testCase{
		name:       "test-awsresourcepoolsource-granted-in-sync",
		source:     "account-vpcs",
		namespace:  "default",
		spec:       object{"region": "us-west-1"},
		discovered: []object{{"identifier": "vpc-0b5c6d"}, {"identifier": "vpc-0a1b2c"}},
		observedPool: observedPool("account-vpcs", "default",
			[]string{"vpc-0a1b2c", "vpc-0d3e4f"},
			map[string]string{"default/team-a-req": "vpc-0a1b2c"}),
		wantInventory: []string{"vpc-0b5c6d", "vpc-0a1b2c"},
		wantDrifted:   []string{},
		wantCondition: object{
			"type":    "Drifted",
			"status":  "False",
			"reason":  "InSync",
			"message": "2 item(s) discovered; inventory matches the query",
		},
	}
}
