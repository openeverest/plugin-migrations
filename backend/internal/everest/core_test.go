package everest

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func envOf(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

func TestLocateCore(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want Location
	}{
		{
			name: "both variables set",
			env: map[string]string{
				URLEnv:          "https://openeverest.example.com/",
				NamespaceEnv:    "everest-system",
				PodNamespaceEnv: "plugins",
			},
			want: Location{URL: "https://openeverest.example.com", URLFrom: URLEnv, Namespace: "everest-system", NamespaceFrom: NamespaceEnv},
		},
		{
			name: "no URL: core's default Service in OPENEVEREST_NAMESPACE",
			env:  map[string]string{NamespaceEnv: "everest-system", PodNamespaceEnv: "plugins"},
			want: Location{URL: "http://openeverest-server.everest-system.svc:8080", Namespace: "everest-system", NamespaceFrom: NamespaceEnv},
		},
		{
			name: "no namespace: core runs beside the plugin",
			env:  map[string]string{URLEnv: "http://core:8080", PodNamespaceEnv: "openeverest-system"},
			want: Location{URL: "http://core:8080", URLFrom: URLEnv, Namespace: "openeverest-system", NamespaceFrom: PodNamespaceEnv},
		},
		{
			name: "neither variable: the default Service in the pod's namespace",
			env:  map[string]string{PodNamespaceEnv: "openeverest-system"},
			want: Location{URL: "http://openeverest-server.openeverest-system.svc:8080", Namespace: "openeverest-system", NamespaceFrom: PodNamespaceEnv},
		},
		{
			name: "blank values are unset",
			env:  map[string]string{URLEnv: " ", NamespaceEnv: " ", PodNamespaceEnv: " openeverest-system "},
			want: Location{URL: "http://openeverest-server.openeverest-system.svc:8080", Namespace: "openeverest-system", NamespaceFrom: PodNamespaceEnv},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := LocateCore(envOf(test.env))
			if err != nil {
				t.Fatalf("LocateCore: %v", err)
			}
			if got != test.want {
				t.Fatalf("LocateCore = %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestLocateCoreNoNamespace(t *testing.T) {
	// A URL alone is not enough: the namespace is part of the contract.
	for _, env := range []map[string]string{{}, {URLEnv: "http://core:8080"}} {
		_, err := LocateCore(envOf(env))
		if err == nil {
			t.Fatalf("LocateCore(%v): want an error", env)
		}
		for _, name := range []string{NamespaceEnv, "openeverest.namespace", PodNamespaceEnv} {
			if !strings.Contains(err.Error(), name) {
				t.Errorf("error %q does not name %s", err, name)
			}
		}
	}
}

func TestLocateCoreBadURL(t *testing.T) {
	for _, raw := range []string{"openeverest-server:8080", "ftp://core", "http://", "http://core/?a=b", "http://core/#x"} {
		_, err := LocateCore(envOf(map[string]string{URLEnv: raw, PodNamespaceEnv: "ns"}))
		if err == nil {
			t.Errorf("LocateCore(%s=%q): want an error", URLEnv, raw)
			continue
		}
		if !strings.Contains(err.Error(), "openeverest.url") {
			t.Errorf("error %q does not name openeverest.url", err)
		}
	}
}

func TestURLHint(t *testing.T) {
	def, _ := LocateCore(envOf(map[string]string{PodNamespaceEnv: "openeverest-system"}))
	if hint := def.URLHint(); !strings.Contains(hint, "the default for OpenEverest in namespace openeverest-system (from POD_NAMESPACE)") || !strings.Contains(hint, "openeverest.url") {
		t.Errorf("default URLHint = %q", hint)
	}
	set, _ := LocateCore(envOf(map[string]string{URLEnv: "http://core:8080", PodNamespaceEnv: "ns"}))
	if hint := set.URLHint(); !strings.Contains(hint, "http://core:8080 (from OPENEVEREST_URL)") {
		t.Errorf("URLHint = %q", hint)
	}
}

func TestConnectionErrorSaysWhatToSet(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	unreachable := server.URL
	server.Close()
	client := NewClientAt(Location{URL: unreachable, URLFrom: URLEnv, Namespace: "ns", NamespaceFrom: NamespaceEnv})
	err := client.CheckAccess(context.Background(), "jwt", InstanceRef{K8sCluster: "main", Namespace: "shop", Name: "orders"})
	if !errors.Is(err, ErrUpstream) || !strings.Contains(err.Error(), "check OPENEVEREST_URL (Helm value openeverest.url)") {
		t.Fatalf("CheckAccess on an unreachable core = %v", err)
	}
}
