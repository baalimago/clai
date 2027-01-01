# Premade worklog profiles and their discoverability

## Goal

clai ships six role profiles for the worklog system (`orchestrate`, `plan`, `validate`, `work`,
`review`, `fix`) as premade local profiles.
A fresh installation can run `clai -p orchestrate q <worklog dir>` and the orchestrator spawns one
clai process per lifecycle step by profile name.

## Glossary

| Term            | Meaning                                                                                                                               |
| --------------- | ------------------------------------------------------------------------------------------------------------------------------------- |
| Premade profile | One of the six role profiles clai seeds into `<config>/profiles/` from `examples/profiles/`.                                          |
| Seed marker     | `<config>/premade_profiles.json`: the names an installation has already been offered.                                                 |
| Role profile    | A profile a worklog role runs as: `plan`, `validate`, `work`, `review`, `fix`; `orchestrate` drives them.                             |
| Worker          | One clai process an orchestrator starts with `clai -ro -summarize=false -p <profile> q <brief>`.                                      |
| Descriptor      | Prompt text injected into the system prompt that tells the model what it may load or select, as `<available_skills>` does for skills. |
| `-p` selector   | The profile name `-p` selects: the JSON file stem in `<config>/profiles/`.                                                            |

## Flows

### Every writable clai run seeds missing premade profiles

```text
clai <command>, writable config dir (not -r, no NoCreateConfig)
  │
  ▼
migrateConfigs -> seedPremadeProfiles (phase 1)
  ├─ name in premade_profiles.json ── skip
  ├─ profiles/<name>.json exists ───── record name, leave file untouched
  ├─ profiles dir missing ──────────── create it (0755)
  ▼
write profiles/<name>.json from examples/profiles embed (0644)
  ▼
write premade_profiles.json {seeded: [fix, orchestrate, plan, review, validate, work]}
  ▼
profile schema migration runs over profiles/*.json as before
```

Holds: I1, I2 · P1–P4.

### Run the worklog system

```text
user: clai -p orchestrate q <worklog dir>
  │
  ▼
orchestrate profile (strong; file tools + cmd + async_cmd*; skills pinned to clai-subagents@1)
  │  loads clai-subagents, then starts one worker per step:
  │  clai -ro -summarize=false -p plan|validate|work|review|fix q <brief>
  ▼
workers edit <worklog>/*.md and the repo; gates run at step start and end
```

Holds: I3, I4 · P4.

### Discover installed profiles in any text query

```text
setupTextConfig (phase 3)
  │  profiles.ListSummaries(confDir): profiles/*.json -> Summary{Name, Description}
  ▼
profiles.DescriptorBlock(summaries)
  │  "" when there are none, else <available_profiles> with one <profile> per entry
  ▼
setupSystemPrompt: base prompt + skills descriptor + <available_profiles> + lookback
  ▼
model sees every installed profile and picks `-p <name>` or spawns one as a worker
```

Holds: I5, I6 · P5–P7.

## Status board

**Line:** waiting on human: phase 3

| #   | Node                               | Parent | Class    | Interface                                                                                                                                                                                        | Status      |
| --- | ---------------------------------- | ------ | -------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ----------- |
| 1   | Premade profile seeding            | root   | contract | `internal/setup` seeds the six embedded role profiles once into `<config>/profiles/` and records offered names in `premade_profiles.json`                                                        | Complete    |
| 2   | Role profiles and docs             | root   | contract | The six worklog role profile JSONs, their docs table and the `examples.md` link, with validation and contract tests                                                                              | Complete    |
| 2.1 | Worker skill continuation API text | root   | contract | `examples/skills/clai-subagents/SKILL.md`: `-dre` and `chat continue` recover the stored profile, model and tools                                                                                | Complete    |
| 3   | Profile discovery descriptor       | root   | contract | `internal/profiles` lists installed profiles as summaries and renders the `<available_profiles>` block; every text query's `Configurations.ProfilesDescriptor` carries it into the system prompt | In Progress |

## Scope

- The maintainer's `worklog-*` skills (in `~/Projects/public/skills`, installed at `~/.agents/skills`)
  keep their own prompt text; deduplicating them against `examples/profiles/orchestrate.json` is a
  follow-up outside this repository. `examples/profiles/orchestrate.json` is the prompt this effort
  keeps current.
- No version tracking in the seed marker: it records names offered once per installation, so a later
  clai version never refreshes or re-offers a premade profile whose name is recorded (P2).
- No `clai profiles list` output change and no new `load_profile` tool: the descriptor is prompt
  text only, and selecting a profile stays `-p <name>` / `-prp <target>`.
- The profile schema keeps version `1.0`: `description` was already a defined string member, so
  phase 3 only removes its `x-clai: unread` mark (P8).
- No descriptor for `photo`, `video` or `audio` runs; only text queries (`internal/text`).
- No change to how a worker is spawned beyond the existing `-p <profile> q <brief>` flags and the
  `clai-subagents` skill.
- No Hub publication of the six profiles; the prompts name `cchub:clai/<name>` as their future
  address, and installing from the Hub is documented but not done here.
- No new tool and no change to profile selection, profile precedence, or `ProfileOverrides`.

## Root facts

Invariants:

| ID  | Statement                                                                                                                                                                                                                                         | Binds     |
| --- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------- |
| I1  | Seeding is one-time and non-destructive: an existing profile file is never overwritten, a name recorded in `premade_profiles.json` is skipped even when its file is gone, and read-only / no-create runs seed nothing.                            | phase 1   |
| I2  | A fresh config dir receives all six premade profiles byte-identical to the embedded examples; the seed marker is written only after every profile file it names has been written.                                                                 | phase 1   |
| I3  | Every file in `examples/profiles/*.json`, the six role profiles included, passes `clai profiles validate` with no findings, and the docs list each role profile and its run command.                                                              | phase 2   |
| I4  | The worker skill text states the continuation contract: `-dre` and `chat continue` recover the stored profile, model and tools; a flag is repeated only to override them.                                                                         | phase 2.1 |
| I5  | Every text query's system prompt lists exactly the installed `profiles/*.json` profiles once, sorted by file stem, each with name, description and run hint; no block when there are none; a broken profile file never fails the prompt.          | phase 3   |
| I6  | `description` is a typed string member of the profile schema that clai reads (its `x-clai: unread` mark is gone) and survives loading and migration; it reaches the model only through `<available_profiles>`, never as the system prompt itself. | phase 3   |

Parameters:

| Parameter           | Default                                                                                                                      | Decided by                           |
| ------------------- | ---------------------------------------------------------------------------------------------------------------------------- | ------------------------------------ |
| P1 Seed marker      | `<config>/premade_profiles.json`, `{"seeded":[...]}` sorted; local, never synced                                             | plan, 2026 premade-profile design    |
| P2 Marker meaning   | names offered once per installation, not versions; no refresh on upgrade                                                     | plan, 2026 premade-profile design    |
| P3 Seeding skips    | `utils.ReadonlyConfig` (`-r`) and `utils.NoCreateConfig` runs                                                                | plan, matching config migration `Q5` |
| P4 Premade set      | `fix`, `orchestrate`, `plan`, `review`, `validate`, `work`                                                                   | plan, 2026 premade-profile design    |
| P5 Descriptor shape | `<available_profiles>` with one `<profile>` per entry: `<name>`, `<description>`, `<run>clai -p <name> q</run>`; XML-escaped | plan, 2027-01-01 review              |
| P6 Descriptor place | appended after the skills descriptor, before the lookback descriptor                                                         | plan, 2027-01-01 review              |
| P7 Failure policy   | broken profile file skipped by the descriptor list; unreadable profiles dir returns an error naming it                       | plan, 2027-01-01 review              |
| P8 Profile schema   | schema version stays `1.0`; `properties.description` loses only its `x-clai: unread` mark                                    | plan, 2027-01-01 validation V1-01    |

## Validation policy

### Gates

```sh
env -u OPENAI_API_KEY -u ANTHROPIC_API_KEY -u OPENROUTER_API_KEY make qa
go vet ./...
go run github.com/mibk/dupl@latest -t 80 .   # no clone group beyond the count at the effort's start
```

Golden regeneration: none. No diagnostic golden captures the system prompt; the e2e goldens are
inline expectations edited by hand.

### Human checks

- **phase 3, discoverability:** with a funded key and the maintainer's `worklog-*` skills installed,
  ask `clai q "How do you orchestrate a complicated task?"` and a second time from a fresh
  `CLAI_CONFIG_DIR` where the premade profiles were seeded. Pass: the answer names
  `clai -p orchestrate q <worklog dir>` without the user mentioning profiles, and the
  `<available_profiles>` block names an installed profile with its description.

## Findings

| ID    | Severity | Node | Owner      | Status      | Summary                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| ----- | -------- | ---- | ---------- | ----------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| R1-01 | major    | root | plan       | Closed +wip | Installed profiles were invisible to the model: only skills carried a system-prompt descriptor, so the model followed `worklog-*` skills; phase 3 adds `<available_profiles>` (review, 2027-01-01)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| V1-01 | blocker  | 3    | plan       | Closed +wip | check 9 · phase 3 Interface `Profile.Description` (phase-3-profile-discovery-descriptor.md:44-49): `description` is a profile member the repository pins as unread — `internal/profile/schema.json:31` carries `"x-clai": "unread"`, and `internal/profile/schema_test.go` `TestUnreadKeys` (line 83) keeps the unread set at `["$schema","description"]` and fails when `text.Profile` reads one. Measured: with the declared field added to `internal/text/conf.go`, `go test ./internal/profile/...` fails `TestUnreadKeys: description is marked unread but text.Profile reads it` (`internal/setup`, `internal/text` pass). The phase lists only `internal/profiles/descriptor.go` and `internal/text/conf.go`, so a worker that follows the interface cannot pass `make qa`; the property clause I6 relies on (that `description` is a profile schema member clai reads) is guaranteed by no provider clause or interface path. Declare the schema change in the phase Interface, Scope and I6: drop the unread mark from `internal/profile/schema.json`, shrink the expected unread set in `TestUnreadKeys` and the extra list of `TestSchemaPropertiesMatchProfile` (`internal/profile/schema_test.go`), and check `internal/profile/testdata/conformance.json` |
| V1-02 | major    | 2    | fix        | Closed +wip | check 4 · clauses .3–.7 and acceptance criteria 2–5 have no `Test cases` row (phase-2-role-profiles-and-docs.md:31-44, 51-55, 57-63): the three test rows prove only `.1`, `.2` and I3, and criteria 2–5 name proofs that are not tests (`clai profiles validate examples/profiles/<name>.json`, `jq` on `orchestrate.json`, the doc sections). A malformed description, a missing Hub address, a drifted `orchestrate` skill pin or a re-broken worker skill text would pass the whole suite. Add rows: unit rows over the six JSON files for `.3`–`.5` (description, Hub line, pinned skill, worker command shape) and command rows for `.6`/`.7` (grep the README table and `SKILL.md` for each file and the recovery sentence), and re-point criteria 2–5 to them                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| V1-03 | major    | 1    | fix        | Closed +wip | check 4 · four `Error management` rows name no test or repeatable command (phase-1-premade-profile-seeding.md:82-85): "none (same branch as .4)", "none (embed is compile-checked)", "none", "none" for the stat failure other than not-exist, the missing embedded file, the mkdir/write failure and the `migrateConfigs` warning, though clause `.4` promises all four. Add a test per branch (a `profiles` path that cannot be stat-ed, an unreadable profile dir for mkdir, an unwritable profile dir for the write, a pre-existing corrupt marker under `ConfigRunPrep` for the warning path), or a repeatable command                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| V1-04 | major    | 1, 2 | fix        | Closed +wip | check 4 · invariants bound to phases 1 and 2 are cited by no clause: I1 and I2 bind phase 1 and none of `seedPremadeProfiles` `.1`–`.4` cites either (phase-1-premade-profile-seeding.md:33-44), and I3 and I4 bind phase 2 and none of clauses `.1`–`.7` cites either (phase-2-role-profiles-and-docs.md:28-44); only the acceptance and test rows cite them. Cite I2 in phase 1 `.1`, I1 in `.2`/`.3`, I3 in phase 2 `.1`/`.2`, I4 in `.7` (phase 3's I5/I6 sit only in the `ProfilesDescriptor` and `Description` comments; keep them there and add them to the clauses that read the file)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| V1-05 | major    | root | maintainer | Closed +wip | check 1 · the journal's sign-offs cannot be shown current (README.md:171-172): `2027-01-01 · maintainer · README signed` and `interfaces 1–3 signed` carry no `README <sha8>` or `phases <N:sha8,...>` design digests, and the interface sign-off is preceded by no `Ready` verdict. Current projections are `README 7e3baa17`, `1:2c25f346`, `2:34169001`, `3:5d91d447`. After this cycle returns `Ready`, record `… · maintainer · README signed · README <sha8>` and `… · maintainer · interfaces 1–3 signed · V{round} · README <sha8> · phases 1:<sha8>,2:<sha8>,3:<sha8>`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| V1-06 | minor    | 2    | plan       | Closed +wip | check 7 · phase 2 bundles three surfaces into one interface (phase-2-role-profiles-and-docs.md:12-44): the six role profile JSONs, their docs table and `examples.md` link, and the `clai-subagents` worker skill continuation text (`.4`, `.7`), which is independent of the profiles and of I3. Consider moving the skill-text correction to its own leaf phase at the next re-plan; the verdict is unaffected                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| V2-01 | major    | 3    | fix        | Closed +wip | check 10 · phase-3-profile-discovery-descriptor.md:140-142 `## Human required` says `None.` while the README Validation policy names `phase 3, discoverability` (README.md:160-164) as a human check that needs a funded key (a paid run) and the maintainer's machine-local `worklog-*` skills: add an actionable section giving the artifact produced (the two answers and the `<available_profiles>` block), the exact stopping point (`waiting on human: 3` once the gates and `Test_e2e_query_prompt_lists_premade_profiles` are green), and the agent's before and after steps, matching the README Human checks entry                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            |

## Session journal

- 2027-01-01 · plan · README drafted; phases 1–2 retroactive from the working tree, phase 3 is the review follow-up
- 2027-01-01 · work · phase 1 Complete · retroactive: internal/setup/premade_profiles.go, premade_profiles_test.go, config_lifecycle.go hook, examples/profiles/embed.go, architecture/config.md, e2e/confdir_e2e_test.go (+wip)
- 2027-01-01 · work · phase 2 Complete · retroactive: six role profile JSONs, examples/profiles/README.md, examples.md, e2e/remote profile validate test and fake bins (+wip)
- 2027-01-01 · work · phase 2.1 Complete · retroactive: examples/skills/clai-subagents/SKILL.md continuation recovery text, split from phase 2 by V1-06 (+wip)
- 2027-01-01 · review · phase 1 round 1 Ready · retroactive sign-off: go test ./internal/setup/... -run 'Premade|ConfigRunPrep': ok
- 2027-01-01 · review · phase 2 round 1 Ready · retroactive sign-off: clai profiles validate examples/profiles/\*.json: no findings
- 2027-01-01 · plan · phase 3 added: profile discovery descriptor (follow-up to R1-01)
- 2027-01-01 · maintainer · R1-01 closed · re-plan · phase 3 added
- 2027-01-01 · plan · phase 2 re-planned: worker skill continuation text split into leaf phase 2.1 (V1-06)
- 2027-01-01 · validate · V1 all Not ready · go build ./... and go vet ./internal/setup/... ./internal/profile/... ./examples/...: ok · clai profiles validate examples/profiles/{orchestrate,plan}.json: no findings · go test ./internal/setup/... ./internal/profile/...: ok · go test ./internal/text/ -run TestExampleProfiles: ok (16/16) · go test ./e2e/remote/ -run 'Test_e2e_examples_profiles_validate|Test_e2e_profile_validate_valid': ok · go test ./e2e/ -run 'Test_e2e_query_seeds_premade_profiles_once|Test_e2e_raw_run_does_not_migrate_profiles': ok · go test ./internal/profile/... -run TestUnreadKeys with phase 3's text.Profile.Description added in a scratch edit (reverted): FAIL schema_test.go:83 description is marked unread but text.Profile reads it · check 2 (assembled phase 1 and 3 Interface blocks against internal/profiles and internal/text): inspection, no clash, all consumed members exist · notes: 4
- 2027-01-01 · fix · V1-01, V1-02, V1-03, V1-04, V1-06 closed · phase 3 declares the schema change (P8, I6) · phase 2 split (2.1) · tests added in internal/text/worklog_profiles_test.go, internal/setup/premade_profiles_test.go and e2e/confdir_e2e_test.go · go test ./internal/setup ./internal/text ./internal/profile -run 'Premade|ConfigRunPrep|seedPremade|TestWorklog|TestWorkerSkill|TestExampleProfiles|TestUnreadKeys|TestSchemaPropertiesMatchProfile' -count=1: ok · V1-05 waits for V2 Ready
- 2027-01-01 · validate · V2 all Not ready · go build ./... and go vet ./...: ok · go test ./internal/... ./examples/... -count=1: ok · go test ./e2e/... -count=1: ok · go test ./internal/setup/ -run 'Premade|ConfigRunPrep' -v: 10/10 ok · go test ./internal/text/ -run 'TestWorklog|TestWorkerSkill' -v: 4 ok · go test ./e2e/ -run 'Test_e2e_query_seeds_premade_profiles_once|Test_e2e_corrupt_premade_marker_warns_and_runs' -v: ok · go test ./e2e/remote/ -run 'Test_e2e_examples_profiles_validate|Test_e2e_profile_validate_valid' -v: ok · check 2 (phase 3 Interface compiled in a scratch edit: go build ./... ok, TestUnreadKeys fails as .s1 declares, TestSchemaPropertiesMatchProfile ok; reverted): inspection ok · go list -deps ./internal/profiles: no internal/text cycle · go test ./internal/profile/..., ./internal/text/ -count=1: ok · current design digests: README 3ff87322, 1:5d50bf31, 2:f89c2954, 2.1:4df32934, 3:00a7776d (the next interface sign-off must cover 2.1) · notes: 5
- 2027-01-01 · fix · V2-01 closed · phase 3 Human required filled, Goal retroactive phases, criterion 7 parameter, phase 2 replan line · notes: 0
- 2027-01-01 · validate · V3 all Ready · go build ./... and go vet ./...: ok · go test ./internal/setup ./internal/text ./internal/profile -count=1: ok · go test ./e2e/ -run 'Test_e2e_query_seeds_premade_profiles_once|Test_e2e_corrupt_premade_marker_warns_and_runs' -count=1 -v: 2/2 ok · go test ./e2e/remote/ -run 'Test_e2e_examples_profiles_validate|Test_e2e_profile_validate_valid' -count=1 -v: 2/2 ok · check 2: phase 3 Interface block unchanged since V2's scratch build, re-checked by inspection (no clash for Summary/ListSummaries/DescriptorBlock in internal/profiles; go list -deps ./internal/profiles and ./internal/profile carry no internal/text, so no cycle when internal/text imports internal/profiles; loadProfile in internal/text and utils.LoadConfigFromFile exist): ok · changed text since V2 (phase 3 Human required, README Goal, phase 2 replan line) passes checks 1-10; V1-01..V1-04, V1-06 and V2-01 verified closed, none regressed · V1-05 stays Open for the post-verdict maintainer sign-off: current design digests README a0c64f30, 1:5d50bf31, 2:f89c2954, 2.1:4df32934, 3:23e1d90c (the sign-off must cover phase 2.1; V1-05's quoted digests 7e3baa17/2c25f346/34169001/5d91d447 are stale) · notes: 5 (1: V1-05's quoted digests stale, see above; 2: phase 3 Human required records `date · maintainer · human check phase 3 · <result>` — the journal format carries `<commit or +wip>` before `<result>` — and does not say to set `**Line:** waiting on human: 3`; 3: both ListSummaries and DescriptorBlock clauses start at .1, so test rows proving `.3` are ambiguous, unchanged since V1; 4: phase 1 test row `Test_e2e_corrupt_premade_marker_warns_and_runs` proves P7, which is phase 3's failure policy; 5: I5 is cited on DescriptorBlock/ProfilesDescriptor but not on a ListSummaries clause, though I5 binds it; unchanged since V1)
- 2027-01-01 · maintainer · README signed · README a0c64f30
- 2027-01-01 · maintainer · interfaces 1–3 signed · V3 · README a0c64f30 · phases 1:5d50bf31,2:f89c2954,2.1:4df32934,3:23e1d90c
- 2027-01-01 · maintainer · V1-05 closed · sign-off digests recorded on V3 Ready
- 2027-01-01 · work · phase 3 waiting on human
