package gitops

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/stack"
)

// Every machine's data goes into the repository as one stream each, made
// first if new; then restic forgets by keep.
func TestOffsiteBacksUpEveryMachine(t *testing.T) {
	have := map[string][]string{"main": {"garrison/ns", "garrison/system"}, "node2": {"garrison/ns"}}
	var calls []string
	run := func(ctx context.Context, _ []string, _ []byte, name string, args ...string) ([]byte, error) {
		call := apply.NodeOf(ctx) + ": " + name + " " + strings.Join(args, " ")
		calls = append(calls, call)
		switch {
		case name == "kubectl" && slices.Contains(args, "--selector"):
			return []byte("main node2"), nil
		case name == "zfs" && args[0] == "list" && args[1] == "-H" && args[3] == "name":
			if slices.Contains(have[apply.NodeOf(ctx)], args[len(args)-1]) {
				return nil, nil
			}
			return nil, errors.New("no such dataset")
		}
		return nil, nil
	}
	var backups []string
	inited := false
	restic := func(_ context.Context, env []string, stdin io.Reader, args ...string) ([]byte, error) {
		if !slices.Contains(env, "RESTIC_PASSWORD=pw") {
			t.Errorf("env %v", env)
		}
		switch args[0] {
		case "cat":
			if !inited {
				return nil, errors.New("no repository")
			}
		case "init":
			inited = true
		case "backup":
			b, _ := io.ReadAll(stdin)
			backups = append(backups, args[3]+"="+string(b))
		}
		calls = append(calls, "restic "+strings.Join(args, " "))
		return nil, nil
	}
	source := func(_ context.Context, node string, send []string, use func(io.Reader) error) error {
		return use(strings.NewReader("stream of " + node + " " + send[len(send)-1]))
	}
	c := &Config{Run: run}
	b := stack.Backup{To: "rest:http://backup/garrison", Keep: stack.Keep{Daily: 7}}
	if err := c.backUp(context.Background(), restic, source, []string{"RESTIC_PASSWORD=pw"}, b, "20261130-030000"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"/main/ns.zfs=stream of main garrison/ns@offsite-20261130-030000",
		"/main/system.zfs=stream of main garrison/system@offsite-20261130-030000",
		"/node2/ns.zfs=stream of node2 garrison/ns@offsite-20261130-030000",
	}
	if strings.Join(backups, "\n") != strings.Join(want, "\n") {
		t.Errorf("backups:\n%s", strings.Join(backups, "\n"))
	}
	if !inited || !slices.Contains(calls, "restic forget --tag garrison --group-by host,paths --prune --keep-daily 7") {
		t.Errorf("calls:\n%s", strings.Join(calls, "\n"))
	}
	if got := redact("s3:https://key:secret@s3.example.com/b"); got != "s3:https://…@s3.example.com/b" {
		t.Errorf("redact %q", got)
	}
}
