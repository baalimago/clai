# Phase 3 — Profile discovery descriptor

**Parent:** root · **Class:** contract · [README](README.md)

## Goal

Make every text query's system prompt list the installed local profiles, with each profile's name,
description and run hint, so the model can choose `clai -p orchestrate q <worklog dir>` on its own.

## Interface

Written to `internal/profiles/descriptor.go`, `internal/text/conf.go`,
`internal/profile/schema.json` and `internal/profile/schema_test.go`.

```go
// internal/profiles/descriptor.go
package profiles

// Summary is one installed profile as the system prompt shows it.
type Summary struct {
	Name        string
	Description string
}

// ListSummaries reads every top-level *.json file in <confDir>/profiles, sorted
// by file stem, and takes each file's "description".
//   .1 A missing profiles directory returns an empty list and no error.
//   .2 A file that cannot be read or is not a JSON object is skipped; the
//      remaining profiles still list.
//   .3 An unreadable profiles directory returns an error naming the directory.
//   .4 Name is the file stem: the string -p selects. Description is empty when
//      the file has none. (I6)
func ListSummaries(confDir string) ([]Summary, error)

// DescriptorBlock renders installed profiles for the system prompt, or "" when
// summaries is empty.
//   .1 Each entry is <profile><name>N</name><description>D</description><run>clai -p N q</run></profile>;
//      <description> is omitted when empty. (I5)
//   .2 Names and descriptions are XML-escaped; entries keep summaries' order.
//   .3 The block opens with a line saying the profiles are local and selected
//      with -p or spawned as `clai -p <name> q <brief>`.
func DescriptorBlock(summaries []Summary) string

// internal/text/conf.go
type Profile struct {
	// Description is the profile's "description": shown to the model only
	// through ProfilesDescriptor, never as the run's system prompt. (I6)
	Description string `json:"description,omitempty"`
	// … existing fields unchanged
}

type Configurations struct {
	// ProfilesDescriptor is the installed-profiles block injected into the
	// system prompt after the skills descriptor. (I5, I6, P6)
	ProfilesDescriptor string `json:"-"`
	// … existing fields unchanged
}
```

Schema contract in `internal/profile/schema.json` and `internal/profile/schema_test.go`:

- `.s1` `properties.description` is `{ "type": "string" }` without the `"x-clai": "unread"` mark;
  the profile schema `Version` stays `1.0`, because `description` was already a defined string
  member. (I6)
- `.s2` `TestUnreadKeys` expects the unread set `["$schema"]`; `TestSchemaPropertiesMatchProfile`
  drops `"description"` from its extra list so the member is checked against
  `text.Profile.Description string`; `internal/profile/testdata/conformance.json` needs no row.
  (I6)

`setupTextConfig` (`internal/text/setup_querier.go`) fills
`tConf.ProfilesDescriptor = profiles.DescriptorBlock(summaries)` from
`profiles.ListSummaries(confDir)`; a `ListSummaries` error returns
`diag.Errorf("list profiles for descriptor: %w", err)`. `setupSystemPrompt` appends a non-blank
`ProfilesDescriptor` after `SkillsDescriptor` and before `LookbackDescriptor`; the profile's
`description` still never becomes the system prompt itself. (I5, I6, P6)

Consumes: profile `description` from the six role profiles (phase 2); `text.Profile` and
`internal/profile` schema (repository).

## Acceptance criteria

| #   | Criterion | Proves | Proof |
| --- | --------- | ------ | ----- |
| 1   | A seeded config dir's text query carries `<available_profiles>` naming `orchestrate` with its description and `clai -p orchestrate q` | I5, P5 | `Test_setupTextConfig_setsProfilesDescriptor`, `Test_e2e_query_prompt_lists_premade_profiles` |
| 2   | Summaries are sorted by file stem and use the stem, not the `name` field | .4 | `TestListSummaries_sortedByFileStem` |
| 3   | A missing profiles dir yields no block and no error | .1 | `TestListSummaries_missingDirIsEmpty`, `TestDescriptorBlock_empty` |
| 4   | A broken profile file is skipped, the rest still list; an unreadable dir is an error | .2, .3, P7 | `TestListSummaries_skipsBrokenProfile`, `TestListSummaries_unreadableDirErrors` |
| 5   | Text is XML-escaped; entries keep order; empty description omits the element | .1, .2, .3 | `TestDescriptorBlock_rendersAndEscapes` |
| 6   | `description` is a read string member of the profile schema, survives loading/migration, and never becomes the system prompt | I6, .s1, .s2 | `Test_ProfileDescriptionSurvivesLoad`, `TestUnreadKeys`, `TestSchemaPropertiesMatchProfile`, `Test_setupTextConfig_setsProfilesDescriptor` |
| 7   | The prompt order is base, skills, profiles, lookback and blank descriptors add nothing | I5, P6 | `Test_setupSystemPrompt_ConcatenatesDescriptors`, `Test_setupSystemPrompt_BlankDescriptorsAddNothing` |

## Test cases

| Test | Level | Proves | Given | Then | Must not |
| ---- | ----- | ------ | ----- | ---- | -------- |
| `TestListSummaries_sortedByFileStem` | unit | .4, 2 | `b.json` with `name: "alpha"`, `a.json` with description | `[a, b]`, names `a`, `b`; `b` has empty description | use the `name` field as selector |
| `TestListSummaries_missingDirIsEmpty` | unit | .1, 3 | temp dir without `profiles/` | empty list, nil error | error |
| `TestListSummaries_skipsBrokenProfile` | unit | .2, 4 | valid profile + `{broken` + non-JSON file | only the valid profile listed | return an error or list the broken one |
| `TestListSummaries_unreadableDirErrors` | unit | .3, 4 | `<confDir>/profiles` is a regular file | error naming the dir | panic or empty success |
| `TestDescriptorBlock_empty` | unit | .1, 3 | empty summaries | `""` | emit an empty block |
| `TestDescriptorBlock_rendersAndEscapes` | unit | .1–.3, 5 | two summaries, one with `<&">` in description and one empty | header mentions `-p`; entries in order, escaped (`&lt;`), empty description omitted | unescaped markup |
| `Test_ProfileDescriptionSurvivesLoad` | unit | I6 | profile JSON with `description` | `loadProfile` returns `Description` populated; `Prompt` unchanged | put description into `Prompt` |
| `TestUnreadKeys` | unit | .s1, .s2, I6 | the embedded profile schema | unread set is `["$schema"]`; `text.Profile` reads `description` | keep `description` marked unread |
| `TestSchemaPropertiesMatchProfile` | unit | .s1, .s2, I6 | `text.Profile` with `Description string` | schema `description` is a string member matched to the Go field by name, not via the extra list | bypass the field check |
| `Test_ProfileDescriptionRoundTripMigration` | unit | .s1, I6 | profile JSON with `description` loaded through `LoadConfigFromFile` | `description` stays in the loaded profile and in the file after migration | drop `description` on rewrite |
| `Test_setupSystemPrompt_ConcatenatesDescriptors` | unit | 7 | all three descriptors set | base + skills + profiles + lookback in that order | interleave |
| `Test_setupSystemPrompt_BlankDescriptorsAddNothing` | unit | 7 | blank `ProfilesDescriptor` | prompt unchanged | add whitespace |
| `Test_setupTextConfig_setsProfilesDescriptor` | integration | 1, 6, I5 | temp confDir with `profiles/orchestrate.json` (description set) | `ProfilesDescriptor` contains `orchestrate`, its description and `clai -p orchestrate q`; `SystemPrompt` is not the description | select or mutate profiles |
| `Test_setupTextConfig_unreadableProfilesDirErrors` | integration | .3 | `<confDir>/profiles` is a regular file | error `list profiles for descriptor: …` | run a query |
| `Test_e2e_query_prompt_lists_premade_profiles` | command | 1, I5 | fresh confDir, `clai -cm test q hello` | the request's system prompt contains `<available_profiles>` and `orchestrate` | non-zero status |

## Error management

| Failure | Expected outcome | Test |
| ------- | ---------------- | ---- |
| profiles dir missing | no descriptor, no error | `TestListSummaries_missingDirIsEmpty` |
| one profile unreadable or malformed | profile skipped, others listed | `TestListSummaries_skipsBrokenProfile` |
| profiles dir unreadable | `setupTextConfig` returns `list profiles for descriptor: <err>` | `Test_setupTextConfig_unreadableProfilesDirErrors` |
| `description` is not a read schema member | schema and profile tests fail naming `description` | `TestUnreadKeys`, `TestSchemaPropertiesMatchProfile` |

## Golden diff

None.

## Removes

None.

## Local facts

- `skills.Manager.DescriptorBlock` is the pattern: header line, XML-ish entries, empty string when
  none.
- `setupSystemPrompt` appends `SkillsDescriptor` then `LookbackDescriptor`; the profile block goes
  between them (P6).
- `selectProfile` already treats the file stem as the `-p` selector; the descriptor matches it.
- `internal/profile/schema.json:31` marks `description` `"x-clai": "unread"` and
  `internal/profile/schema_test.go:31,77` pin that mark; `TestSchemaPropertiesMatchProfile` passes
  `"$schema", "description"` as extra members (V1-01).

## Human required

Artifact: a dated note in the notebook's `codebases/imago/clai/` with the question, the answer line
naming `clai -p orchestrate q <worklog dir>`, and the `<available_profiles>` entries seen. Stopping
point: after phase 3's code is in and its gates are green, before the phase 3 review.

Pre-agent steps: none.

Post-agent steps (maintainer): run the README human check `phase 3, discoverability`: with a funded
key and the maintainer's `worklog-*` skills installed, ask
`clai q "How do you orchestrate a complicated task?"`, then ask again from a fresh
`CLAI_CONFIG_DIR` where the premade profiles were seeded. Record the result in the journal as
`date · maintainer · human check phase 3 · <result>`.

## Implementation notes

| Run   | Commit      | Command                                                       | Result                                                          |
| ----- | ----------- | ------------------------------------------------------------- | --------------------------------------------------------------- |
| start | 0e608e8+wip | env -u *_API_KEY make qa; go vet ./...; dupl -t 80 .          | all packages passed, 0 failed; vet ok; dupl 50 clone groups     |
| end   | 0e608e8+wip | env -u *_API_KEY make qa; go vet ./...; dupl -t 80 .          | all packages passed, 0 failed; vet ok; dupl 50 clone groups     |
| end   | 0e608e8+wip | env -u *_API_KEY make qa; go vet ./...; dupl -t 80 .          | all packages passed, 0 failed; vet ok; dupl 50 clone groups     |

Andon: none.
Surprises:

- The saved conversation JSON escapes `<` and `>` as `\u003c`/`\u003e`; the e2e row decodes the conversation and asserts on the system message.

Waiting on human: code and gates are green; next is the maintainer's README human check `phase 3, discoverability`, then the phase 3 review.

## Review findings

None.