# `clai decide`: decision models

`clai decide|d` asks a decision model a questions document about an input and
prints the typed answers, with probabilities, as one JSON line. A decision
model answers closed questions (yes/no, a choice, a graded score, a box in an
image) in one forward pass and bills input tokens only. The command is
stateless: no conversation, no previous-query record, no directory binding,
no summary, no tools, no profile. It never builds the chat querier.

```text
clai decide|d [-dm <model>] [-img <path>]... <questions-file> [input...]
```

- `<questions-file>` is read once, without seeking, so `/dev/fd/N` works,
  and never past `MaxDocumentBytes` (4 MiB): a larger document exits 2
  (`invalid_document`), so `clai decide /dev/zero x` stops at 4 MiB.
- The input is the remaining arguments. Piped stdin follows the query
  convention (`utils.PromptFrom`): it replaces `{}`, or is appended. Stdin
  that is wholly an image is attached, as for `query` (`imageinput`). Stdin is
  buffered once and capped at `MaxInputBytes` (32 MiB), as are the input
  arguments together: far above the largest route's limit (262,144 tokens)
  and the 20 MiB a piped image may take. Over it exits 2 (`invalid_input`).
- `-dm`/`-decision-model` overrides `decisionConfig.json`'s model.
- `-img`/`-image` is repeatable; on a route that takes no images it exits 2.
  With images and no text (from `-img`, a piped image, or both), the images
  are the whole input: when the text is empty, `Collect` is retried with an
  empty prompt, as `text.collectFrom` does for a profile.
- `clai decide -h` exits 0; it is a consumer's preflight.

## Key files

| File | Role |
|---|---|
| `internal/decision/decision.go` | the seam: `Decider`, `Request`, `Reply`, `Answer`, `Usage`, the reply v1 encoding |
| `internal/decision/questions.go` | `ParseQuestions`: the questions document v1, in document order |
| `internal/decision/limits.go` | `Limits`, `KeyRule`, `Limits.Validate`, `EstimateTokens` |
| `internal/decision/route.go` | `Route`, `Router`, `Resolved`, `DeciderConfig`, `VendorDefaults` |
| `internal/decision/keyed.go` | the keyed dialect: `KeyedQuestions`, `KeyedAnswers`, the answer builders |
| `internal/decision/systemone.go` | `SystemOneDecide`: the System One shape Jev and OpenRouter share |
| `internal/decision/http.go` | `Post.Send`: one JSON request, failures classified; `NewClient`, decide's HTTP client |
| `internal/decision/price.go` | `Price`, the vendor config's `price` key, and `CostUSD` |
| `internal/decision/errors.go` | `Code`, `Error`: the exit status and the `-json` record's `code` |
| `internal/decision/route/route.go` | `Routes()`: the production route table |
| `internal/decision/decidecmd/` | the command: flags, `CheckArgs`, `CompleteArgs`, input and its caps, `decisionConfig.json`, `ModelSource` and the ladder, vendor configs, `Delegate` |
| `internal/vendors/{jev,gemini,openai,openrouter}/decide.go` | each family's `DecisionRoute()`, limits row and adapter |
| `internal/text/rf_delegation.go` | `query -rf` with a `jev-*` model: the deprecation notice, and the hand-off to `Delegate` |
| `internal/decision/decisiontest/` | the stand-in provider the adapter and e2e tests share |

## Flow

```text
cli.Run → CheckArgs (bad flag, no questions file: exit 2)
  → decidecmd.run
      read <questions-file> (≤ 4 MiB) → decision.ParseQuestions (exit 2)
      input: args + stdin (≤ 32 MiB; {} or appended) + images   (exit 2)
  → CommandDeps.Decide
      decisionConfig.json (created from DefaultConfig)
      choose: Router.Resolve(model) → known-models / NonDecision → key
              → the ladder, for the config's default model only
      vendor config: refused unless one file in the config dir; created or
              given its url and default price
      Route.Limits(wire).Validate(document, input, images)    (exit 2)
      Route.New(DeciderConfig).Decide(ctx, Request)           (exit 1 on failure)
              no redirect followed; 60 s to the headers, 120 s in all
      answers checked: values in [0, 1], the score mean    (exit 1)
      reply.CostUSD = price × usage
      one line on the raw stdout                            (exit 1 on failure)
```

## The seam

`internal/decision` sits below the vendors, as `internal/imagegen` does for
images. `Decider.Decide(ctx, Request) (Reply, error)` is the one interface.
Each vendor package exports `DecisionRoute() decision.Route`: its family
pattern, key variable, match rule, known non-decision rule, vendor config
defaults, limits row and constructor. `internal/decision/route.Routes()` lists
them, `cli.DefaultDeps` puts the list in `Deps.DecisionRoutes`, and
`decidecmd.CommandDeps.Routes` receives it; `decision.NewRouter` is built per
run. There is no `init()` and no package-level registry. Usage travels in the
`Reply`. The package is internal; it goes public with the lightweight-import
core.

## Questions document v1

```json
{"version": 1,
 "questions": {
   "urgent": {"type": "noul", "instructions": "…", "criteria": {"true": "…", "false": "…"}},
   "kind":   {"type": "choice", "instructions": "…", "criteria": {"bug": "…", "feature": "…"}},
   "risk":   {"type": "score", "instructions": "…", "criteria": ["low", "medium", "high"]},
   "where":  {"type": "box", "instructions": "…"}}}
```

It is the Jev/Gemini keyed dialect made a superset. `ParseQuestions` checks
the structure: `version` 1, a non-empty `questions` object without repeated
ids, a known `type`, no unknown member, `criteria` an object of `true`/`false`
for `noul`, a non-empty object for `choice`, a non-empty array for `score`, and
none for `box`. `instructions` and criteria values may be any JSON, as Jev
takes them; a route that needs strings says so in its limits. Question and
option order is kept everywhere: in the request and in the reply.

## Route limits

The document is validated against the **target route's own limits**
(`Limits.Validate`), never their intersection. A failure exits 2 with a
message naming the route, the question and the bound; nothing is sent. A zero
bound means the provider documents none, and the route takes the permissive
side.

| Route | Questions | Choice | Score levels | Box | Images | Question id | Option key | Text only | Tokens |
|---|---|---|---|---|---|---|---|---|---|
| jev | no limit | 1–255 | 1–10 | yes, with an image | png, jpeg | any | any | no | 64Ki a request, 32Ki input + one question |
| gemini | 1–1,000 | 2–255 | 2–255 | no | png, jpeg, webp | 1–64 `[A-Za-z0-9_-]` | 1–128 chars, ≤512 bytes, no edge space | yes, instructions required | 262,144 |
| openai | 1–400 | ≥1 | 2–10 | no | png, jpeg, webp, gif | any | any | yes, instructions required | undocumented |
| openrouter | undocumented | ≥1 | ≥1 | only `typesafe/jev*` slugs | png, jpeg | 1–64 `[A-Za-z0-9_-]` | any | no | undocumented |

Sources: docs.typesafe.ai/api and /models; aistudio.google.com/docs/decisions-api;
developers.openai.com/api/docs/guides/decisions; openrouter.ai's Decisions guide
and API reference. Where a row says undocumented or any, the provider does not
document a bound.

Tokens are checked against `EstimateTokens`, a lower bound of the count
(bytes / 8; text averages about 4 bytes a token). A document it refuses is over
the limit; one near the limit is left to the provider. Images are not counted.
A box question needs an image (`-img`) on every route.

## Routing, the default model and the ladder

The vendor family picks the adapter (`Router.Resolve`, first match wins):
`or:<slug>` → OpenRouter `/api/alpha/decisions`, `jev-*` → TypeSafe
`/v1/systemone`, `gemini*` → Gemini `/v1beta/decisions`, `gpt*` → OpenAI
`/v1/decisions`. `chat:` is reserved: exit 2, "chat models are not decision
models". Anything else exits 2, "unknown vendor family".

`decisionConfig.json` (`decidecmd.Configurations`, created from
`DefaultConfig` on first use, upgraded like every mode config):

| Key | Default | Meaning |
|---|---|---|
| `model` | `jev-latest` | the model without `-dm` |
| `ladder` | `jev-latest`, `gemini-decision-1`, `gpt-6-luna` | the compose-time fallback order of the default `model` |
| `known-models` | the providers' decision models on 2026-11-26 | Jev's four, `gemini-decision-1`, `gpt-6-luna`, and OpenRouter's 44 `output_modalities=decisions` models |

A model on `known-models` is a decision model. A model off the list in a
known family is sent anyway, with one stderr notice, unless its vendor knows
it as a non-decision model (`Route.NonDecision`): a `gemini*` name without
`decision`, or an OpenAI image model. That exits 2.

The ladder is walked **at compose time only** (`decidecmd.choose`), and
**only for `decisionConfig.json`'s default model** (`ModelSource`
`ConfigDefault`). A named model, from `-dm` or a delegated `query -rf`
(`Named`), is asked or refused: its missing key exits 2 (`missing_key`) naming
the key, and the input never reaches another vendor. For the default model,
the model itself must route; if its key is missing, the ladder's entries after
it (or the whole ladder, when it is not on it) are tried in order, skipping an
entry that does not route or has no key, with one notice naming each skip. No
candidate with a key exits 2 (`missing_key`) with the first key's remedy. A
request that was sent is never retried on another model, not on an error and
not on throttling, so one run never mixes probability scales. The reply's
`model` names the model that answered.

## Reply v1

```json
{"type": "decision", "version": 1, "model": "<model that answered>",
 "answers": {"<id>": <answer>},
 "usage": {"input_tokens": n, "output_tokens": n} | null,
 "cost_usd": n | null}
```

| Answer | Shape |
|---|---|
| noul | `{"type":"noul","noul":p}` |
| choice | `{"type":"choice","choice":k,"confidence":c\|null,"probabilities":{k:p}}` |
| score | `{"type":"score","score":Σ i·pᵢ,"confidence":c\|null,"legend":{"0":…},"probabilities":{"0":p}}` |
| box | `{"type":"box","box":{"top","bottom","left","right"},"confidence":c\|null}` |
| refusal | `{"type":"refusal"}`, plus `reason` when the provider gives one |

`model` is the provider's (`jev-1.14.0`) when it reports one, else the model
asked. Probabilities follow the document's option or level order; `legend` is
the document's levels. `score` is Σ i·pᵢ, rounded to 1e-12, whenever the
probabilities cover every level, so a provider's rounded score never
disagrees with its own probabilities; the provider's `score` is used only when they do not, and must
lie between the first and the last level. A missing answer, an answer of
another type, one missing its value, and any value out of range (a noul, a
probability, a confidence or a box edge outside [0, 1], or a non-finite
number) is a bad reply: `bad_reply`, exit 1.

The line is written to the raw stdout in both formats: under `-json` it is
already a record, typed `decision`.

## Exit codes and errors

Every failure is a `*decision.Error{Code}`. `Code.ExitStatus()` gives the exit
status through `internal.ExitCoder`, and `ErrorCode()` gives the `code` of the
`-json` error record (`diag`'s JSON presenter adds it for any error with an
`ErrorCode`).

| Exit | Codes |
|---|---|
| 0 | a reply |
| 1 | `request_failed` (transport, a timeout, a redirect, a non-200 status decoded by `generic.ResponseError` with the vendor's decoder), `bad_reply` (unmappable, out of range, or unencodable), `write_failed` (the reply could not be written to stdout) |
| 2 | `invalid_document` (also over 4 MiB), `invalid_input` (also over 32 MiB), `unknown_model` (also a model whose vendor config would leave the config dir), `missing_key`, `unsupported` (an image or box the route cannot take), `config` (a broken config, an unusable vendor url) |

`CheckArgs` gives a bad flag and a missing questions file exit 2 too:
`cli.run` honours an `ExitCoder` from a command's `CheckArgs`
(`internal.ExitCodeOf`). A flag typed before the command still goes through
the dispatcher and exits 1.

## The HTTP client

`decision.NewClient` is decide's client (`Post.Send` uses it when no client is
injected). It follows no redirect (`http.ErrUseLastResponse`): a 3xx is
returned and fails the request (`request_failed`), so a key header such as
Gemini's `x-goog-api-key` never reaches another host. A decision call is one
non-streaming request, so it waits at most `ResponseHeaderTimeout` (60 s) for
the reply headers and `RequestTimeout` (120 s) for the whole exchange; a
provider that trickles bytes fails at 120 s instead of holding the run. An
unparseable vendor-config url is reported without the url, which can hold a
password.

## Prices

`cost_usd` is usage times the `price` in the model's vendor config, the key
the cost manager reads (`input_usd_per_token`, `input_cached_usd_per_token`,
`output_usd_per_token`), plus decide's `input_cache_write_usd_per_token`.
A cached or cache-write token without its own price costs the input price.
An absent or all-zero price is unpriced: `cost_usd` is null, never a false 0.
OpenRouter's `usage.cost` is never used (credits, and only the fee under
BYOK).

| Vendor config | Seeded price | Source |
|---|---|---|
| `typesafe_jev_<model>.json` | $0.042/M input, output free (`jev.Default.Price`, so the text vendor's file carries it too) | docs.typesafe.ai/models |
| `google_decision_<model>.json` | $0.10/M input, output none | aistudio.google.com/docs/pricing#gemini-decision |
| `openai_decision_<model>.json` | $0.10/M input, $0.01/M cached, $0.125/M cache write, output not billed | developers.openai.com/api/docs/pricing (gpt-6-luna) and the Decisions guide |
| `openrouter_decision_<slug>.json` | none: null until the user, or `clai calibrate`, sets one | — |

Decisions use their own `decision` vendor configs, apart from the chat files,
because a chat model's price (gpt-6-luna bills output) is not its decision
price. Jev keeps `typesafe_jev_<model>.json`, since Jev only answers
questions. A route names its file with `decision.VendorConfigFile`
(`<vendor>_<kind>_<model>.json`, a `/` in the model becoming `_`, as the text
vendors do), and `loadVendorConfig` refuses a name that is not one file in the
config dir (a path separator, `..` or `\`): `-dm 'jev-x/../../repo/evil'`
exits 2 (`unknown_model`) before any file is read or created and before the
key is sent anywhere. `loadVendorConfig` creates the file from the route's defaults and
adds a missing `url` or default `price`, keeping every other key (such as the
cost manager's `price_unavailable_at`); a readonly run writes nothing. The
`url` is the test seam: the e2e rows point it at a stand-in.

OpenAI's estimate uses the short-context rates; its long-context input
($0.20/M above the long-context threshold) is not modelled.

## Verified wire shapes (2026-11-26, live)

**Jev** (`POST https://api.typesafe.ai/v1/systemone`, `Authorization: Bearer`).
Request `{"model","state","questions"}`, the questions verbatim; with images,
`state` is `[text, ref…]` and `assets` maps each ref to
`{"type":"image","format":"png|jpeg","data_base64"}`, with
`TypeSafe-Danger-Zone-Images: true` (also sent for a box question). Reply
`{"model":"jev-1.14.0","answers":{…},"usage":{"input_tokens","output_tokens"}}`;
noul has no confidence. Verified: 3 text questions (200, 400 input tokens); a
noul and a box over a 512×512 PNG (200, box 0.09/0.36/0.62/0.88); a 64×64 PNG
answers 400 `{"detail":{"error_type":"api_usage_error","message":"Invalid image
dimensions."}}`, exit 1. `GET /v1/models` lists `jev-latest` and `jev-preview`.

**Gemini** (`POST https://generativelanguage.googleapis.com/v1beta/decisions`,
`x-goog-api-key`). Request `{"model","input","questions"}`; `input` is the
text, or `[{"type":"text","text"},{"type":"image","data","mime_type"}]`. A
noul's `criteria` is `{"true_description","false_description"}`: Gemini
answers 400 `{"error":{"message":"Unknown parameter 'true' at
'questions.urgent.criteria'.","code":"invalid_request"}}` to Jev's `true`, so
the adapter renames. Reply `{"answers":{…},"usage":{"total_tokens",
"total_input_tokens","input_tokens_by_modality","total_output_tokens"}}`, with
no `model`; every answer has `confidence` (a noul's, max(p, 1−p), is dropped:
reply v1's noul has none), and probabilities are maps keyed by option or level
index. Verified: 3 text questions (200, 235 tokens); a noul
and a choice over a PNG (200, `top_right` at 0.995).

**OpenAI** (`POST https://api.openai.com/v1/decisions`, `Authorization:
Bearer`, model `gpt-6-luna`). Request `{"model","input","questions":[…]}`:
`noul` becomes `predicate` with its criteria appended to the instructions
("True when: …", "False when: …"); `choice` becomes `choices:[{value,
description}]`; `score` becomes `levels:[{label:"<index>", description}]`.
With images, `input` is one user message of `input_text` and `input_image`
data URLs. Reply `{"model","answers":[{type,name,probability|choice|score,
probabilities:[{value,(label,)probability}],confidence}],"usage":{
"input_tokens","input_tokens_details":{"cached_tokens","cache_write_tokens"},
"output_tokens":0,…}}`; a refusal is `{"type":"refusal","name"}`. Verified: 3
text questions (200); a choice over a PNG came back as a refusal, mapped to
`{"type":"refusal"}`; the same image alone answered a predicate at 1.0.

**OpenRouter** (`POST https://openrouter.ai/api/alpha/decisions`,
`Authorization: Bearer`). The System One request verbatim (`model` is the slug
after `or:`); the reply adds `id`, `provider`, `usage.cost`,
`usage.is_byok` and `usage.input_tokens_details.cached_tokens`. Not verified
live: the account's key answers 401 `{"error":{"message":"User not
found.","code":401}}` on `/api/v1/key` and on the decisions endpoint, which
clai maps to an auth failure, exit 1. `GET /api/v1/models?output_modalities=
decisions` (no key needed) listed the 44 models seeded in `known-models`. The
adapter's fixture is reconstructed from the API reference.

## `query -rf` with a `jev-*` model (deprecated)

Before decide, Jev was a text vendor whose questions came from `-rf`
(`json_schema.schema` was the questions map) and whose `state` was every user
message of the chat (`jev.stateFromChat`). For one release
(`text.RfJevRemovalRelease`, v1.15.0), `newTextSession` calls
`text.rfDelegation`:

- Whenever `-rf` is set and the model, or any model of the alias it names,
  is `jev-*`, one stderr notice names `clai decide` and the removal release.
- When the named model itself is `jev-*` and the prompt is the whole input,
  the run is handed to `decidecmd.CommandDeps.Delegate` (through
  `QueryCommandDeps.DelegateQuestions`): the map is wrapped as
  `{"version":1,"questions":…}`, and the run is a decide run with a named
  model: same reply line, same exit codes, no ladder, no persistence. The
  input is the query's prompt and the images of its last message.
- A run whose input holds more than the prompt is not delegated, because
  decide's one input text would drop the rest: `-g` files, `-re`/`-dre`/
  `-reply-to` context, or a continued chat's history (more than one user
  message). Neither is a run through an alias. These stay on the Jev text
  vendor, which sends every user message as its state, as before.

The delegation and the Jev text vendor's questions-from-`-rf` code
(`jev.questionsFromResponseFormat`, `HandleError`, `text.vendorErrorHandler`)
are removed in v1.15.0; until then `pkg/agent` callers that pass a questions
map through `WithResponseFormat` still reach the text vendor.

## Testing

- `internal/decision`: the document, every limit, the reply encoding, the
  keyed mapping (refusal, the score mean, box, usage, every out-of-range
  value), `Post` failures, the client's redirect and timeout, the redacted
  url error and `Price.CostUSD`.
- Each adapter: an httptest stand-in (`decisiontest.Serve`) checks the request
  shape and maps the live-captured reply in its `testdata/`.
- `decidecmd`: exit 0, 1 and 2, the compose-time ladder and the named model
  that never walks it, `decisionConfig.json` defaults, vendor configs and the
  traversal refusal, the caps, image-only input, `cost_usd`, `CheckArgs`,
  `CompleteArgs` and the delegation.
- `e2e/decide_e2e_test.go`: duls's `/dev/fd/N '{}'` call with no
  persistence, the exit codes with whether anything was sent, the `-json`
  `code`, `decide -h`, `/dev/zero` as the document, a named model without its
  key, and `-rf` runs with `-g`, `-re` and an alias, which stay on the Jev
  text vendor; `e2e/ephemeral_structured_e2e_test.go` pins the delegation.

## Gotchas

- `decide` reads the config dir directly and never runs `ConfigRunPrep`,
  which migrates chat state. `utils.LoadConfigFromFile` scaffolds the config
  dir as any first run does (`conversations/`, `profiles/`, `mcpServers/`,
  `skills/`, `shellContexts/`), so `conversations/` stays empty and
  `shellContexts/default.json` appears.
- `decisionConfig.json` and the decision vendor configs are per machine:
  `clai cloud` does not sync them, and `clai config list|schema|validate`
  does not cover them. `clai config edit` lists `decisionConfig.json` under
  general config (its `*Config.json` glob), never with the model files, and
  its chat-model picker skips the `<vendor>_decision_<model>.json` files.
- Gemini clamps nouls to 0.01–0.99; Jev and OpenAI return 0 and 1. That is
  why the ladder never crosses vendors after a request.
- A Jev image smaller than its minimum dimensions answers 400; the minimum is
  undocumented.

## Related

[cmd-dispatch.md](./cmd-dispatch.md), [config.md](./config.md),
[output.md](./output.md), [errors.md](./errors.md),
[query.md](./query.md), [images.md](./images.md).
