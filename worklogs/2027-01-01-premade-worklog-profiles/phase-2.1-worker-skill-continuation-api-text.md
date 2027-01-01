# Phase 2.1 — Worker skill continuation API text

**Parent:** root · **Class:** contract · [README](README.md)

## Goal

Make the `clai-subagents` skill state the continuation contract the code implements: `-dre` and
`chat continue` recover the stored profile, model and tools.

## Interface

Written to `examples/skills/clai-subagents/SKILL.md`.

Clauses:

- `.1` The `-dre` follow-up section says `-dre` recovers the stored profile, model and tools from
  the bound chat, and that flags are repeated only to override them deliberately; the reply-shape
  flags (`-ro` or `-json`, `-summarize=false`) stay per call.
- `.2` The shared-directory `chat continue` section says `chat continue` recovers the stored
  profile, model and tools, and that flags are repeated only to override them. (I4)

Consumes: None.

## Acceptance criteria

| #   | Criterion | Proves | Proof |
| --- | --------- | ------ | ----- |
| 1   | Both follow-up paths state the stored profile, model and tools are recovered | .1, .2, I4 | `TestWorkerSkillStatesTheRecoveryContract` |

## Test cases

| Test | Level | Proves | Given | Then | Must not |
| ---- | ----- | ------ | ----- | ---- | -------- |
| `TestWorkerSkillStatesTheRecoveryContract` | unit | .1, .2, I4 | `examples/skills/clai-subagents/SKILL.md` | contains `` `-dre` recovers the stored profile, model, and tools `` and `` `chat continue` recovers the stored profile, model, and tools `` | keep the old "repeat every flag" text only |

## Error management

None.

## Golden diff

None.

## Removes

None.

## Local facts

- The recovery behaviour is `a312949 feat: Keep profile, model and tools across chat continuations`;
  this phase only aligned the skill text with it.

## Human required

None.

## Implementation notes

Retroactive, Complete (+wip): `examples/skills/clai-subagents/SKILL.md` updated;
`TestWorkerSkillStatesTheRecoveryContract` added in `internal/text/worklog_profiles_test.go`
(split from phase 2 by V1-06).

## Review findings

None.