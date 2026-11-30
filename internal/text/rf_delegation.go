package text

import (
	"context"
	"slices"
	"strings"

	"github.com/baalimago/clai/internal/decision"
	"github.com/baalimago/clai/internal/models"
	"github.com/baalimago/clai/internal/runenv"
	pub_models "github.com/baalimago/clai/pkg/text/models"
)

// RfJevRemovalRelease is the release that removes `query -rf` for jev-*
// models: the delegation to clai decide and the Jev text vendor's
// questions-from--rf code (architecture/decide.md).
const RfJevRemovalRelease = "v1.15.0"

// DelegateQuestionsFunc answers a -rf questions map for a jev-* model through
// clai decide's Decider. The delegation lasts one release
// (architecture/decide.md).
type DelegateQuestionsFunc func(ctx context.Context, model string, questions map[string]any, input string, images []decision.Image) error

// rfDelegation handles `query -rf <file>` with a jev-* model. Whenever -rf is
// set and the model, or any model its alias resolves to, is a jev-* model, it
// prints the deprecation notice. It returns the querier that hands the run to
// clai decide when the named model is jev-* and the prompt is the whole
// input; it returns nil, leaving the run to the Jev text vendor, when the
// input holds more: -g files, -re/-dre or -reply-to context, or a continued
// chat's history, which the Jev text vendor sends as its state and decide's
// one input text cannot. It never builds the chat querier.
func rfDelegation(ctx context.Context, conf *Configurations, delegate DelegateQuestionsFunc) models.Querier {
	if conf.ResponseFormat == nil {
		return nil
	}
	jev := jevModelOf(conf)
	if jev == "" {
		return nil
	}
	runenv.Noticef(ctx, runenv.SubsystemDecide, "query -rf with %s is deprecated and is removed in %s; use: clai decide -dm %s <questions-file> [input...], whose document is {\"version\": 1, \"questions\": <your json_schema.schema>}", jev, RfJevRemovalRelease, jev)
	if delegate == nil || conf.ResponseFormat.Schema == nil || jev != conf.Model || carriesMoreThanThePrompt(conf) {
		return nil
	}
	var images []decision.Image
	if n := len(conf.InitialChat.Messages); n > 0 {
		for _, part := range conf.InitialChat.Messages[n-1].Parts {
			if img, ok := part.(pub_models.ImagePart); ok && len(img.Data) > 0 {
				images = append(images, decision.Image{Data: img.Data, MIME: img.MIME})
			}
		}
	}
	return delegatedQuestions{
		run: func(ctx context.Context) error {
			return delegate(ctx, conf.Model, conf.ResponseFormat.Schema.Schema, conf.PostProccessedPrompt, images)
		},
	}
}

// jevModelOf is the run's jev-* model: the model itself, or the first jev-*
// model of the alias it names; "" when there is none.
func jevModelOf(conf *Configurations) string {
	candidates, err := conf.ModelAliases.Resolve(conf.Model)
	if err != nil {
		candidates = []string{conf.Model}
	}
	if i := slices.IndexFunc(candidates, func(m string) bool { return strings.HasPrefix(m, "jev-") }); i >= 0 {
		return candidates[i]
	}
	return ""
}

func carriesMoreThanThePrompt(conf *Configurations) bool {
	if conf.Glob != "" || conf.ReplyMode || conf.DirReplyMode || conf.ReplyChatID != "" {
		return true
	}
	users := 0
	for _, m := range conf.InitialChat.Messages {
		if m.Role == "user" {
			users++
		}
	}
	return users > 1
}

type delegatedQuestions struct {
	run func(ctx context.Context) error
}

func (d delegatedQuestions) Query(ctx context.Context) error { return d.run(ctx) }

// SuppressCompletionNotification keeps the bell off a reply that is one JSON
// line.
func (delegatedQuestions) SuppressCompletionNotification() bool { return true }
