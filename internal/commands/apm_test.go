package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApmDependenciesRequest(t *testing.T) {
	path, params := apmDependenciesRequest("web", "production", 100, 200)
	if path != "api/v1/service_dependencies/web" {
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

func TestApmEndpointsRequest(t *testing.T) {
	const (
		inbound = `"query":"service:web env:production @span.kind:server"`
		all     = `"query":"service:web env:production"`
		compute = `"compute":[{"aggregation":"count","type":"total"},` +
			`{"aggregation":"avg","metric":"@duration","type":"total"},` +
			`{"aggregation":"pc50","metric":"@duration","type":"total"},` +
			`{"aggregation":"pc75","metric":"@duration","type":"total"},` +
			`{"aggregation":"pc99","metric":"@duration","type":"total"}]`
	)
	cases := []struct {
		name  string
		args  []string
		query string
	}{
		{"received requests by default", []string{"apm", "endpoints", "--service", "web"}, inbound},
		{"every span on request", []string{"apm", "endpoints", "--service", "web", "--all-spans"}, all},
		{"stats counts every span", []string{"apm", "stats", "--service", "web"}, all},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct := &captureTransport{}
			if _, err := runCLI(t, ct, tc.args...); err != nil {
				t.Fatal(err)
			}
			if len(ct.reqs) != 1 {
				t.Fatalf("want 1 request, got %+v", ct.reqs)
			}
			for _, want := range []string{tc.query, compute} {
				if !strings.Contains(ct.reqs[0].Body, want) {
					t.Errorf("body %s\nwant %s", ct.reqs[0].Body, want)
				}
			}
		})
	}
}

func TestApmEndpointsNotes(t *testing.T) {
	const one = `{"data":[{"attributes":{"by":{"resource_name":"r1"},"compute":{"c0":1}}}]}`
	cases := []struct {
		name, body string
		args       []string
		want       []string // parts of stderr, none for an empty one
		not        string
	}{
		{"no requests", "", nil, []string{`"service:web env:production @span.kind:server"`, "--all-spans"}, ""},
		{"no spans at all", "", []string{"--all-spans"}, []string{`"service:web env:production"`, "--env"}, "--all-spans"},
		{"quiet", "", []string{"--quiet"}, nil, ""},
		{"some requests", one, nil, []string{"indexed spans only"}, "no indexed spans"},
		{"some requests, quiet", one, []string{"--quiet"}, nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "stderr")
			f, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			old := os.Stderr
			os.Stderr = f
			stdout, err := runCLIStdout(t, &captureTransport{body: tc.body}, append([]string{"apm", "endpoints", "--service", "web"}, tc.args...)...)
			os.Stderr = old
			if err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			got := string(b)
			if len(tc.want) == 0 && got != "" {
				t.Errorf("stderr %q, want none", got)
			}
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("stderr %q, want %q in it", got, want)
				}
			}
			if tc.not != "" && strings.Contains(got, tc.not) {
				t.Errorf("stderr %q, want no %q", got, tc.not)
			}
			if strings.Contains(stdout, "note:") || !strings.Contains(stdout, `"data"`) {
				t.Errorf("stdout %q, want only the JSON answer", stdout)
			}
		})
	}
}
