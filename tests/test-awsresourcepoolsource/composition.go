package main

import (
	"fmt"
	"os"

	"sigs.k8s.io/yaml"
)

// compositionFile is the package's composition: up runs this program in the
// program's own directory.
const compositionFile = "../../apis/awsresourcepoolsource/composition.yaml"

// queryFunction is the function of the step that asks AWS.
const queryFunction = "upbound-function-aws-query"

// offlineComposition is the package's composition, able to render without AWS.
// Two things differ from the file: the query has no credentials, and it is
// skipped when its target already has data. So the result that a test puts into
// status.discovered reaches compose-poolsource as the query's would. An empty
// result can't be shown this way, because an empty target doesn't count as data.
func offlineComposition() (object, error) {
	bs, err := os.ReadFile(compositionFile)
	if err != nil {
		return nil, err
	}
	var composition object
	if err := yaml.Unmarshal(bs, &composition); err != nil {
		return nil, fmt.Errorf("%s: %w", compositionFile, err)
	}

	spec, _ := composition["spec"].(object)
	pipeline, _ := spec["pipeline"].([]any)
	var queries []object
	for _, s := range pipeline {
		step, _ := s.(object)
		ref, _ := step["functionRef"].(object)
		if ref["name"] == queryFunction {
			queries = append(queries, step)
		}
	}
	if len(queries) != 1 {
		return nil, fmt.Errorf("%s has %d steps with %s, want 1", compositionFile, len(queries), queryFunction)
	}
	query := queries[0]
	input, ok := query["input"].(object)
	if !ok {
		return nil, fmt.Errorf("%s: the step with %s has no input", compositionFile, queryFunction)
	}
	if _, ok := query["credentials"]; !ok {
		return nil, fmt.Errorf("%s: the step with %s has no credentials to remove", compositionFile, queryFunction)
	}
	delete(query, "credentials")
	input["skipQueryWhenTargetHasData"] = true
	return composition, nil
}
