package everest

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Core publishes nothing for its extensions to discover: whoever installs the
// plugin tells it where core is. The OpenEverest extension contract
// (openeverest/openeverest, api/contract/ENVIRONMENT.md) names the settings,
// which the chart sets from the values openeverest.url and
// openeverest.namespace. LocateCore is the same logic as contract.LocateCore
// in github.com/openeverest/openeverest/api/v2; switch to it once that module
// is released.
const (
	// URLEnv is the base URL of OpenEverest's API server, scheme included.
	URLEnv = "OPENEVEREST_URL"
	// NamespaceEnv is the namespace OpenEverest runs in.
	NamespaceEnv = "OPENEVEREST_NAMESPACE"
	// PodNamespaceEnv is the namespace this plugin runs in, from the
	// downward API. It is core's namespace when NamespaceEnv is unset.
	PodNamespaceEnv = "POD_NAMESPACE"

	urlValue       = "openeverest.url"
	namespaceValue = "openeverest.namespace"

	// The name and port of the API server's Service when the core chart's
	// values leave them alone and server TLS is off.
	defaultServiceName = "openeverest-server"
	defaultServicePort = 8080
)

// Location is where the plugin finds core, and where each part of it came
// from, so that errors can say what to set.
type Location struct {
	// URL is the API server's base URL, scheme included, with no trailing
	// slash.
	URL string
	// URLFrom is URLEnv when that variable set URL, or empty when URL is the
	// default for Namespace.
	URLFrom string
	// Namespace is the namespace core runs in.
	Namespace string
	// NamespaceFrom is the variable that set Namespace.
	NamespaceFrom string
}

// LocateCore works out where core is from the environment getenv, such as
// os.Getenv, reads: the namespace is OPENEVEREST_NAMESPACE, else
// POD_NAMESPACE; the URL is OPENEVEREST_URL, else core's default Service in
// that namespace, http://openeverest-server.<namespace>.svc:8080. Values are
// trimmed, and an empty value is unset. It never reads service-link
// variables and never assumes a namespace.
func LocateCore(getenv func(string) string) (Location, error) {
	var loc Location
	for _, env := range []string{NamespaceEnv, PodNamespaceEnv} {
		if ns := strings.TrimSpace(getenv(env)); ns != "" {
			loc.Namespace, loc.NamespaceFrom = ns, env
			break
		}
	}
	if loc.Namespace == "" {
		return Location{}, fmt.Errorf("the namespace OpenEverest runs in is unknown: set %s (Helm value %s), or %s to the namespace this plugin runs in when OpenEverest runs there too",
			NamespaceEnv, namespaceValue, PodNamespaceEnv)
	}

	raw := strings.TrimSpace(getenv(URLEnv))
	if raw == "" {
		loc.URL = fmt.Sprintf("http://%s.%s.svc:%d", defaultServiceName, loc.Namespace, defaultServicePort)
		return loc, nil
	}
	if err := checkURL(raw); err != nil {
		return Location{}, fmt.Errorf("%s %q (Helm value %s): %w", URLEnv, raw, urlValue, err)
	}
	loc.URL, loc.URLFrom = strings.TrimRight(raw, "/"), URLEnv
	return loc, nil
}

// checkURL accepts an absolute http or https URL with a host and no query or
// fragment.
func checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("not a URL")
	}
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return errors.New("must start with http:// or https://")
	case u.Host == "":
		return errors.New("has no host")
	case u.RawQuery != "" || u.Fragment != "":
		return errors.New("must not have a query or a fragment")
	}
	return nil
}

// URLHint is the sentence to add to an error reaching the API server: where
// the plugin looked, and what to set.
func (l Location) URLHint() string {
	if l.URLFrom == "" {
		return fmt.Sprintf("OpenEverest's API server was expected at %s, the default for OpenEverest in namespace %s (from %s); if it runs elsewhere, or serves TLS, set %s (Helm value %s) to its URL",
			l.URL, l.Namespace, l.NamespaceFrom, URLEnv, urlValue)
	}
	return fmt.Sprintf("OpenEverest's API server was expected at %s (from %s); check %s (Helm value %s)",
		l.URL, l.URLFrom, URLEnv, urlValue)
}
