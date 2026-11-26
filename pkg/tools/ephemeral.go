package tools

import (
	"context"
	"maps"
)

// EphemeralEnv tells a nested clai that the run that started it is
// ephemeral, so the workers and commands of an ephemeral run persist no
// conversation either (architecture/chat.md#ephemeral-queries).
const EphemeralEnv = "CLAI_EPHEMERAL"

type ephemeralContextKey struct{}

// WithEphemeralContext marks a tool-call context as one of an ephemeral run,
// so the processes its tools start get EphemeralEnv.
func WithEphemeralContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, ephemeralContextKey{}, true)
}

// InheritsEphemeral reports whether value, the EphemeralEnv a process was
// started with, makes its queries ephemeral.
func InheritsEphemeral(value string) bool {
	return value == "1"
}

// withEphemeralEnv returns env with EphemeralEnv set when ctx is a tool call
// of an ephemeral run, or env unchanged.
func withEphemeralEnv(ctx context.Context, env map[string]string) map[string]string {
	if marked, _ := ctx.Value(ephemeralContextKey{}).(bool); !marked {
		return env
	}
	out := maps.Clone(env)
	if out == nil {
		out = map[string]string{}
	}
	out[EphemeralEnv] = "1"
	return out
}

// withRunEnv is env with everything a run hands down to the processes its
// tools start: the command ban policy and the ephemeral mode.
func withRunEnv(ctx context.Context, env map[string]string) map[string]string {
	return withEphemeralEnv(ctx, withCmdBanEnv(ctx, env))
}
