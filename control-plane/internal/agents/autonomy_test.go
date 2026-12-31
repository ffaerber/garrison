package agents

import (
	"testing"

	"garrison/templates"
)

func TestAutonomy(t *testing.T) {
	for in, want := range map[string]string{"": DecidePeople, "decide: agents\n": DecideAgents, AutonomyText(DecidePeople): DecidePeople} {
		if a, err := ParseAutonomy([]byte(in)); err != nil || a.Decide != want {
			t.Errorf("%q: %v %+v", in, err, a)
		}
	}
	for _, bad := range []string{"decide: robots\n", "decide: agents\nwho: me\n"} {
		if _, err := ParseAutonomy([]byte(bad)); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
	for file, people := range map[string]bool{
		"members.yaml": true, "autonomy.yaml": true, "secrets/token.yaml": true, ".sops.yaml": true, "restores/r.yaml": true,
		"moves/m.yaml": true, "migrations/x.yaml": true, "transfers/t.yaml": true, "./members.yaml": true, "domains.yaml": true,
		"stacks/todo.yaml": false, "routines.yaml": false, "grants.yaml": false, "publishes.yaml": false, "README.md": false,
	} {
		if (PeopleDecide(file) != "") != people {
			t.Errorf("%s: %q", file, PeopleDecide(file))
		}
	}
}

// A new unit starts with the human in the loop off: its config's
// autonomy.yaml lets the agents decide.
func TestANewUnitBootstrapsAlone(t *testing.T) {
	data := templates.File(templates.Unit, AutonomyFile)
	if a, err := ParseAutonomy([]byte(data)); err != nil || !a.Agents() {
		t.Errorf("%v %+v:\n%s", err, a, data)
	}
}
