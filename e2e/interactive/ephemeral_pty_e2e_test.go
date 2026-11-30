//go:build linux

package interactive

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/baalimago/clai/e2e/e2etest"
)

// Test_e2e_ephemeral_generated_image_on_a_terminal pins an ephemeral run
// whose stdout is a terminal, where images are otherwise presented: the
// generated image is kept in memory, no image line or file is made, and the
// run succeeds.
func Test_e2e_ephemeral_generated_image_on_a_terminal(t *testing.T) {
	f := newImageFixture(t)
	fake := harness.UseFakeImageGenerator(t, e2etest.PNG(t, 9))
	master, slave := e2etest.OpenPTY(t)
	read := make(chan []byte, 1)
	go func() {
		terminal, _ := io.ReadAll(master)
		read <- terminal
	}()
	old := os.Stdout
	os.Stdout = slave
	status := harness.Run([]string{"-ephemeral", "-t", "generate_image", "-cm", "test", "q", "draw tool_generate_image"})
	os.Stdout = old
	_ = slave.Close()
	terminal := <-read
	_ = master.Close()

	if status != 0 || len(fake.Requests()) != 1 {
		t.Fatalf("status %d, requests %d, terminal %q", status, len(fake.Requests()), terminal)
	}
	if !strings.Contains(string(terminal), "kept in memory, not saved") {
		t.Fatalf("terminal %q lacks the kept-in-memory tool result", terminal)
	}
	if _, err := os.Stat(f.assetDir()); !os.IsNotExist(err) {
		t.Fatalf("stat %s = %v, want no asset dir", f.assetDir(), err)
	}
}
