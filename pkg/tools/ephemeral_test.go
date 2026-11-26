package tools

import (
	"context"
	"testing"

	pub_models "github.com/baalimago/clai/pkg/text/models"
)

// TestClaiRun_handsTheRunDownToItsWorker pins the carrier: a worker of an
// ephemeral run starts with EphemeralEnv, a normal run's does not, and the
// command ban policy travels the same way.
func TestClaiRun_handsTheRunDownToItsWorker(t *testing.T) {
	stubClaiBinary(t, `echo "eph=$`+EphemeralEnv+` ban=$`+CmdBanEnv+` color=$NO_COLOR"`)
	for _, tt := range []struct {
		name string
		ctx  context.Context
		want string
	}{
		{name: "normal", ctx: context.Background(), want: "eph= ban= color=true\n"},
		{name: "ephemeral", ctx: WithEphemeralContext(context.Background()), want: "eph=1 ban= color=true\n"},
		{name: "ephemeral with a ban", ctx: WithCmdBanContext(WithEphemeralContext(context.Background()), []string{"rm"}), want: "eph=1 ban=rm color=true\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resetClaiRuns(t)
			t.Setenv(EphemeralEnv, "")
			t.Setenv(CmdBanEnv, "")
			runID, err := ClaiRun.CallWithContext(tt.ctx, pub_models.Input{"args": "q hi"})
			if err != nil {
				t.Fatalf("CallWithContext: %v", err)
			}
			if stdout, _, exitCode, runErr := awaitRun(t, runID); runErr != nil || exitCode != 0 || stdout != tt.want {
				t.Fatalf("worker stdout = %q (exit %d, %v), want %q", stdout, exitCode, runErr, tt.want)
			}
		})
	}
}

func TestInheritsEphemeral(t *testing.T) {
	for value, want := range map[string]bool{"1": true, "": false, "0": false, "true": false} {
		if got := InheritsEphemeral(value); got != want {
			t.Errorf("InheritsEphemeral(%q) = %t, want %t", value, got, want)
		}
	}
}
