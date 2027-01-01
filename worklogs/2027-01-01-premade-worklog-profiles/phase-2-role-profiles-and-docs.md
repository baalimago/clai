# Phase 2 — Role profiles and docs

**Parent:** root · **Class:** contract · [README](README.md)

## Goal

Ship the six worklog role profile JSONs and document them with their run commands, proven by
validation and contract tests.

## Interface

Written to `examples/profiles/{orchestrate,plan,validate,work,review,fix}.json`,
`examples/profiles/README.md` and `examples.md`.

```text
Profile JSON: {"description": <what it does + how to run it>, "model": <alias>, "use_tools": true,
               "tools": [<file tools, cmd, date, …>], "skills": [<pinned targets>], "prompt": <role text>}

File                              Model    Tools                                   Skills
orchestrate.json                  strong   file tools + cmd + date + async_cmd*   cchub:clai/clai-subagents@1#sha256=bf52c25b…
review.json                       strong   file tools + cmd + date                —
plan.json, validate.json,         cheap    file tools + cmd + date                —
work.json, fix.json
```

Clauses:

- `.1` Each of the six files exists in `examples/profiles/` and is embedded in `Premade` (phase 1);
  the files pass validation and schema loading. (I3)
- `.2` Each file is a valid profile on the file route and on the Remote route; the e2e suite
  validates every `examples/profiles/*.json`. (I3)
- `.3` Each profile's description states what it does and its `clai -p <name> q` run command; each
  prompt opens with its Hub address `cchub:clai/<name>`.
- `.4` `orchestrate` names the pinned `cchub:clai/clai-subagents@1` skill; its prompt tells the
  orchestrator to load that skill, spawn workers as
  `clai -ro -summarize=false -p <profile> q <brief>` with `cwd` = worklog dir, at most 8 at once
  and at most 4 executors in a fleet, and hold the README lock with `flock`.
- `.5` The five worker profiles carry their role procedures in `prompt`: `plan` designs, `validate`
  runs the ten checks, `work` executes one phase between gates, `review` audits a node, `fix`
  closes findings; every role carries `cmd` and `date`, and `use_tools` is true.
- `.6` `examples/profiles/README.md` has a `## Worklog agents` table linking each of the six files
  with its `clai -p <name> query` run command, and `examples.md` links that section.

Consumes: `exampleprofiles.Premade` (phase 1).

## Acceptance criteria

| #   | Criterion | Proves | Proof |
| --- | --------- | ------ | ----- |
| 1   | All six role profiles exist, load as profiles, and pass validation | .1, .2, I3 | `Test_e2e_examples_profiles_validate`, `TestExampleProfiles` |
| 2   | Each profile carries a description with its run command, its model alias, `cmd` and `date` tools, and its Hub address | .3, .5, I3 | `TestWorklogRoleProfilesCarryTheirContracts`, `Test_e2e_examples_profiles_validate` |
| 3   | `orchestrate` pins the worker skill, holds async_cmd tools and names the worker command shape and lock | .4 | `TestWorklogOrchestratePinsTheWorkerSkill` |
| 4   | Docs list all six agents with file links and run commands, and `examples.md` links the section | .6, I3 | `TestWorklogDocsListRoles` |

## Test cases

| Test | Level | Proves | Given | Then | Must not |
| ---- | ----- | ------ | ----- | ---- | -------- |
| `Test_e2e_examples_profiles_validate` | command | .1, .2, I3 | every `examples/profiles/*.json` | `clai profiles validate <path>` exits 0 with empty stdout | skip a file or find a finding |
| `TestExampleProfiles` | unit | .2 | every `examples/profiles/*.json` | loads as `text.Profile`; no Remote-route problems; model and prompt set; MCP packages pinned | accept a profile without model or prompt |
| `Test_e2e_profile_validate_valid` | command | .2 | a valid temporary profile | exit 0, no finding | regress the validator |
| `TestWorklogRoleProfilesCarryTheirContracts` | unit | .1, .3, .5, I3 | the six embedded role profiles | each has its model alias (`strong`: orchestrate, review; `cheap`: the rest), `use_tools`, `cmd` and `date`, a description carrying `clai -p <name> q`, and a prompt carrying `cchub:clai/<name>` | accept a role with no description, wrong alias or no Hub line |
| `TestWorklogOrchestratePinsTheWorkerSkill` | unit | .4 | the embedded `orchestrate.json` | skills is the single pinned `cchub:clai/clai-subagents@1#sha256=…`; tools include `async_cmd`; prompt carries `clai-subagents`, `-summarize=false`, the worker `-p`, `<profile>` args and `flock` | accept a drifted pin or unpinned skill |
| `TestWorklogDocsListRoles` | unit | .6, I3 | `examples/profiles/README.md` and `examples.md` | `## Worklog agents`; `[<name>](./<name>.json)` and `clai -p <name> query` for each of the six; the `#worklog-agents` link in `examples.md` | miss a role link or command |

## Error management

| Failure | Expected outcome | Test |
| ------- | ---------------- | ---- |
| one example profile fails validation | `Test_e2e_examples_profiles_validate` fails naming that file | `Test_e2e_examples_profiles_validate` |
| `examples/profiles` has no JSON files | test fails `no profiles found` | `Test_e2e_examples_profiles_validate` |
| a tool named by a starter profile is absent on PATH | test harness puts stub bins on PATH | `e2e/remote/main_test.go` `FakeBinsSetup` |

## Golden diff

None.

## Removes

None.

## Local facts

- `e2e/remote/main_test.go` puts the executables the starter profiles name on PATH
  (`cat`, `date`, `ffmpeg`, `file`, `find`, `git`, `go`, `ls`, `pwd`, `rg`, `sh`, `tree`) so
  validation does not depend on the developer's host.
- `examples/profiles/embed.go` makes these files both examples and the seed source.
- The worker skill's continuation text moved to phase 2.1 (V1-06).

## Human required

None.

## Implementation notes

Retroactive, Complete (+wip): the six JSONs, `examples/profiles/README.md` (`## Worklog agents`),
`examples.md` link, `Test_e2e_examples_profiles_validate` and the fake bins setup in `e2e/remote/`.

2027-01-01, closing V1-02: added `TestWorklogRoleProfilesCarryTheirContracts`,
`TestWorklogOrchestratePinsTheWorkerSkill` and `TestWorklogDocsListRoles` in
`internal/text/worklog_profiles_test.go`.

2027-01-01 · replan · V1-06: the worker skill continuation text moved to leaf phase 2.1.

## Review findings

None.