module github.com/upbound/configuration-resource-allocator/tests/test-awsresourcepoolsource

go 1.24.9

require (
	dev.upbound.io/models v0.0.0
	k8s.io/utils v0.0.0-20251002143259-bc988d571ff4
	sigs.k8s.io/yaml v1.4.0
)

require (
	github.com/apapsch/go-jsonmerge/v2 v2.0.0 // indirect
	github.com/google/uuid v1.4.0 // indirect
	github.com/oapi-codegen/runtime v1.1.0 // indirect
)

replace dev.upbound.io/models => ../../.up/go/models
