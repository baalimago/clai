package decision

import (
	"fmt"
	"net/http"
	"strings"
)

// DeciderConfig builds one Decider: the model as the provider names it, the
// API key, the endpoint from the vendor config, and the HTTP client (nil is
// NewClient with the default timeouts).
type DeciderConfig struct {
	Model  string
	Key    string
	URL    string
	Client *http.Client
}

// VendorConfigFile is the vendor config's file name for a model, in the
// <vendor>_<kind>_<model>.json scheme the text vendors use: a '/' in the
// model becomes '_', so the name stays one file in the config dir.
func VendorConfigFile(vendor, kind, wire string) string {
	return vendor + "_" + kind + "_" + strings.ReplaceAll(wire, "/", "_") + ".json"
}

// VendorDefaults is what a vendor config holds before the user edits it:
// its file name in the config dir, the endpoint and the price (nil leaves
// the model unpriced).
type VendorDefaults struct {
	File  string
	URL   string
	Price *Price
}

// Route is one vendor family's adapter and its knowledge. Each vendor
// package exports its own; the composition root hands the list to a Router.
type Route struct {
	// Family names the route in messages, such as "jev".
	Family string
	// Pattern is how a model of the family is spelled, such as "jev-*".
	Pattern string
	// KeyEnv is the variable holding the API key.
	KeyEnv string
	// Match reports whether model belongs to the family, and the model as
	// the provider names it.
	Match func(model string) (wire string, ok bool)
	// NonDecision reports a model the vendor is known to serve that is not
	// a decision model; nil knows none.
	NonDecision func(wire string) bool
	Defaults    func(wire string) VendorDefaults
	Limits      func(wire string) Limits
	New         func(cfg DeciderConfig) Decider
}

// Resolved is a model routed to its family.
type Resolved struct {
	Route Route
	// Model is the model as the user named it, Wire as the provider names it.
	Model string
	Wire  string
}

// ChatPrefix is reserved for chat models, which are not decision models.
const ChatPrefix = "chat:"

// Router picks a route by vendor family. It holds the routes it was built
// with and nothing else.
type Router struct {
	routes []Route
}

// NewRouter routes over routes, the first match winning.
func NewRouter(routes []Route) Router {
	return Router{routes: append([]Route(nil), routes...)}
}

// Resolve routes model by its vendor family. A chat: model and a model no
// route matches fail with CodeUnknownModel.
func (r Router) Resolve(model string) (Resolved, error) {
	if strings.HasPrefix(model, ChatPrefix) {
		return Resolved{}, Fail(CodeUnknownModel, fmt.Errorf("decision model %q: chat models are not decision models", model))
	}
	for _, route := range r.routes {
		if wire, ok := route.Match(model); ok {
			return Resolved{Route: route, Model: model, Wire: wire}, nil
		}
	}
	return Resolved{}, Fail(CodeUnknownModel, fmt.Errorf("decision model %q: unknown vendor family; want %s", model, r.families()))
}

func (r Router) families() string {
	names := make([]string, 0, len(r.routes))
	for _, route := range r.routes {
		names = append(names, route.Pattern)
	}
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

// NotDecisionModel fails with CodeUnknownModel when the vendor knows the
// model as one that is not a decision model, and is nil otherwise.
func (r Resolved) NotDecisionModel() error {
	if r.Route.NonDecision == nil || !r.Route.NonDecision(r.Wire) {
		return nil
	}
	return Fail(CodeUnknownModel, fmt.Errorf("decision model %q: %s serves it, but not as a decision model", r.Model, r.Route.Family))
}
