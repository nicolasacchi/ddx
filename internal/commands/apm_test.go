package commands

import "testing"

func TestApmDependenciesRequest(t *testing.T) {
	path, params := apmDependenciesRequest("web-1000farmacie", "production", 100, 200)
	if path != "api/v1/service_dependencies/web-1000farmacie" {
		t.Fatalf("path = %q, want per-service endpoint", path)
	}
	if params.Get("env") != "production" || params.Get("start") != "100" || params.Get("end") != "200" {
		t.Fatalf("params = %v", params)
	}

	path, _ = apmDependenciesRequest("a/b c", "production", 1, 2)
	if path != "api/v1/service_dependencies/a%2Fb%20c" {
		t.Fatalf("path = %q, want escaped service", path)
	}

	path, _ = apmDependenciesRequest("", "production", 1, 2)
	if path != "api/v1/service_dependencies" {
		t.Fatalf("path = %q, want global map without --service", path)
	}
}
