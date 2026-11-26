package route

import (
	"strings"
	"testing"

	"github.com/baalimago/clai/internal/decision"
	"github.com/baalimago/clai/internal/testenv"
)

func TestMain(m *testing.M) { testenv.Main(m) }

func TestRoutesCoverEveryFamilyInMatchOrder(t *testing.T) {
	var families []string
	for _, r := range Routes() {
		families = append(families, r.Family+"="+r.KeyEnv)
	}
	want := "openrouter=OPENROUTER_API_KEY,jev=TYPESAFE_API_KEY,gemini=GEMINI_API_KEY,openai=OPENAI_API_KEY"
	if got := strings.Join(families, ","); got != want {
		t.Fatalf("routes = %s, want %s", got, want)
	}
	router := decision.NewRouter(Routes())
	for model, family := range map[string]string{
		"jev-latest":           "jev",
		"gemini-decision-1":    "gemini",
		"gpt-6-luna":           "openai",
		"or:openai/gpt-6-luna": "openrouter",
	} {
		r, err := router.Resolve(model)
		if err != nil || r.Route.Family != family {
			t.Errorf("%s routes to %+v, %v; want %s", model, r.Route.Family, err, family)
		}
	}
}
