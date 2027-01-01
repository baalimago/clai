# Phase 1 — Premade profile seeding

**Parent:** root · **Class:** contract · [README](README.md)

## Goal

Offer the six embedded worklog role profiles once per installation, without overwriting or
recreating a profile the user owns or deleted.

## Interface

Written to `examples/profiles/embed.go` and `internal/setup/premade_profiles.go`.

```go
// examples/profiles/embed.go
package exampleprofiles

// Premade holds the role profiles seeded into <config-dir>/profiles.
//go:embed orchestrate.json plan.json validate.json work.json review.json fix.json
var Premade embed.FS

// internal/setup/premade_profiles.go
package setup

const premadeProfilesStateFile = "premade_profiles.json"

var premadeProfileNames = []string{"fix", "orchestrate", "plan", "review", "validate", "work"}

type premadeProfilesState struct {
	Seeded []string `json:"seeded"`
}

// seedPremadeProfiles offers each premade profile once.
//   .1 Fresh confDir: writes each name's embedded JSON to
//      <confDir>/profiles/<name>.json (dir 0755, file 0644), then writes
//      <confDir>/premade_profiles.json with every accepted name, sorted. (I2)
//   .2 An existing <name>.json is never overwritten; its name is recorded
//      as seeded. (I1)
//   .3 A name recorded in the state file is skipped even when its file is
//      gone. (I1)
//   .4 A corrupt state file, a stat error other than not-exist, a missing
//      embedded file, or a mkdir/write error returns an error; the state
//      file is not written, so the next run retries.
func seedPremadeProfiles(ctx context.Context, confDir string) error
```

The hook in `internal/setup/config_lifecycle.go` calls `seedPremadeProfiles` inside `migrateConfigs`
only when `!utils.ReadonlyConfig && !utils.NoCreateConfig`; a returned error is a warning, like the
other config migrations.

Consumes: None.

## Acceptance criteria

| #   | Criterion | Proves | Proof |
| --- | --------- | ------ | ----- |
| 1   | A fresh config dir gets all six profiles byte-identical to the embed, and the marker lists them sorted | I2, .1 | `Test_seedPremadeProfiles_freshConfigDirGetsAllSix`, `Test_e2e_query_seeds_premade_profiles_once` |
| 2   | A deleted premade profile stays deleted across runs | I1, .3 | `Test_seedPremadeProfiles_deletedProfileStaysDeleted`, `Test_e2e_query_seeds_premade_profiles_once` |
| 3   | A pre-existing profile file is never overwritten | I1, .2 | `Test_seedPremadeProfiles_doesNotOverwriteExistingProfile` |
| 4   | A complete marker creates nothing | .3 | `Test_seedPremadeProfiles_statePresentCreatesNothing` |
| 5   | A corrupt marker returns an error and seeds nothing | .4 | `Test_seedPremadeProfiles_corruptStateReturnsError` |
| 6   | `ConfigRunPrep` seeds once; a read-only run seeds nothing | I1, P3 | `Test_ConfigRunPrep_seedsPremadeProfilesOnce`, `Test_ConfigRunPrep_rawRunDoesNotSeedPremadeProfiles` |
| 7   | Every seed error branch returns an error and leaves no marker; a corrupt marker during migration only warns and the command runs | .4 | `Test_seedPremadeProfiles_statErrorReturnsError`, `Test_seedPremadeProfiles_mkdirErrorReturnsError`, `Test_seedPremadeProfiles_writeErrorReturnsError`, `Test_e2e_corrupt_premade_marker_warns_and_runs` |

## Test cases

| Test | Level | Proves | Given | Then | Must not |
| ---- | ----- | ------ | ----- | ---- | -------- |
| `Test_seedPremadeProfiles_freshConfigDirGetsAllSix` | unit | .1, I2 | empty temp confDir | all six files equal the embed; marker equals `premadeProfileNames` | leave a profile unseeded |
| `Test_seedPremadeProfiles_deletedProfileStaysDeleted` | unit | .3, I1 | seeded confDir, `plan.json` removed | second seed leaves `plan.json` absent; marker still lists `plan` | recreate `plan.json` |
| `Test_seedPremadeProfiles_doesNotOverwriteExistingProfile` | unit | .2, I1 | `profiles/plan.json` with custom bytes | file unchanged; the other five seeded; `plan` recorded | rewrite the user's file |
| `Test_seedPremadeProfiles_statePresentCreatesNothing` | unit | .3 | marker listing all six, no profiles dir | profiles dir stays missing or empty | create any profile |
| `Test_seedPremadeProfiles_corruptStateReturnsError` | unit | .4 | marker with `{not-json` | error returned; no profile seeded | seed `plan.json` |
| `Test_ConfigRunPrep_seedsPremadeProfilesOnce` | unit | .1, I2 | `CLAI_CONFIG_DIR` temp dir | first `ConfigRunPrep` seeds all six; after removing `plan.json` the second does not recreate it | schema announcements for premade profiles |
| `Test_ConfigRunPrep_rawRunDoesNotSeedPremadeProfiles` | unit | P3 | `utils.ReadonlyConfig = true` | no profile seeded | write any file |
| `Test_e2e_query_seeds_premade_profiles_once` | command | .1, .3 | fresh confDir, `clai -cm test q hello` | six profiles and marker exist; after removing `plan.json` the second run leaves it gone | non-zero status |
| `Test_seedPremadeProfiles_statErrorReturnsError` | unit | .4 | `<confDir>/profiles` is a regular file | error returned; no marker written | seed any profile |
| `Test_seedPremadeProfiles_mkdirErrorReturnsError` | unit | .4 | `<confDir>/profiles` is a dangling symlink | error returned; no marker written | seed any profile |
| `Test_seedPremadeProfiles_writeErrorReturnsError` | unit | .4 | `<confDir>/profiles` exists and is read-only (`0555`) | error returned; no marker written | seed any profile |
| `Test_e2e_corrupt_premade_marker_warns_and_runs` | command | .4, P7 | confDir with `premade_profiles.json` = `{not-json`, `clai -cm test q hello` | exit 0; stderr carries `failed to seed premade profiles`; no `plan.json` | fail the query or seed a profile |

## Error management

| Failure | Expected outcome | Test |
| ------- | ---------------- | ---- |
| Seed marker cannot be parsed | error naming the marker path; nothing seeded | `Test_seedPremadeProfiles_corruptStateReturnsError` |
| `profiles/<name>.json` stat fails other than `ErrNotExist` | error naming the path; marker not written | `Test_seedPremadeProfiles_statErrorReturnsError` |
| embedded premade file missing | `go:embed` fails the build naming the missing file | `go build ./...` |
| mkdir fails | error naming the profiles dir; marker not written | `Test_seedPremadeProfiles_mkdirErrorReturnsError` |
| write fails | error naming the profile path; marker not written | `Test_seedPremadeProfiles_writeErrorReturnsError` |
| seeding fails during `migrateConfigs` | warning `failed to seed premade profiles: <err>`; command continues | `Test_e2e_corrupt_premade_marker_warns_and_runs` |

## Golden diff

None.

## Removes

None.

## Local facts

- `architecture/config.md` documents the seeding, the marker and the read-only skip.
- `utils.WriteFileAtomic` writes the profile and `utils.CreateFile` writes the marker.

## Human required

None.

## Implementation notes

Retroactive, Complete (+wip): `examples/profiles/embed.go`, `internal/setup/premade_profiles.go`,
`internal/setup/premade_profiles_test.go`, the `migrateConfigs` hook in
`internal/setup/config_lifecycle.go`, `architecture/config.md`, and
`Test_e2e_query_seeds_premade_profiles_once` in `e2e/confdir_e2e_test.go`.

2027-01-01, closing V1-03: added `Test_seedPremadeProfiles_statErrorReturnsError`,
`Test_seedPremadeProfiles_mkdirErrorReturnsError`, `Test_seedPremadeProfiles_writeErrorReturnsError`
and `Test_e2e_corrupt_premade_marker_warns_and_runs`.

## Review findings

None.