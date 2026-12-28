package gateway

import (
	"context"
	"strings"
	"testing"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/gitserver/gittest"
)

// Anyone may ask for a blueprint: the platform's account opens the change,
// which holds that blueprint's folder and nothing else.
func TestABlueprintIsProposed(t *testing.T) {
	env, tools := skillGit(t)
	operator := &agents.Agent{Unit: "garrison", Name: "operator", Tools: []string{"propose_blueprint"}}
	propose := func(a args) (string, error) {
		return tools.proposeBlueprint(context.Background(), Person{Name: "bob"}, operator, a)
	}
	const lamps = "areas: [home]\nfor: [switch the lights]\ngives: Lights from the sofa.\nparts:\n  - {name: hub, place: talks to the lamps, kind: ready, software: Hub, stack: hub}\ndone_when: [a lamp goes on]\n"
	const hub = "entrypoint: hub\nservices:\n  hub: {image: \"hub:1.2\", port: 80}\nenvironments:\n  main: {private: true}\n"
	out, err := propose(args{Name: "lights", Description: "Built in home, a lamp went on.", Files: map[string]string{"blueprint.yaml": lamps, "stacks/hub.yaml": hub}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "with the blueprint lights") || !strings.Contains(out, "a root admin must review") {
		t.Errorf("answer: %s", out)
	}
	ch, files := proposed(t, env)
	if len(files) != 2 || files["blueprints/lights/stacks/hub.yaml"] != hub || ch.Author != gittest.Platform || !strings.Contains(ch.Body, "working for bob") {
		t.Errorf("the change by %s: %v\n%s", ch.Author, files, ch.Body)
	}
	if why := blueprintOnly(ch.Head, []string{"blueprints/lights/blueprint.yaml", "blueprints/lights/stacks/hub.yaml"}); why != "" {
		t.Error(why)
	}
	for _, f := range []string{"blueprints/media/blueprint.yaml", "agents/coder/agent.yaml", "blueprints/areas.yaml"} {
		if blueprintOnly(ch.Head, []string{f}) == "" {
			t.Errorf("a blueprint's branch may change %s", f)
		}
	}
	for want, a := range map[string]args{
		"is not a blueprint's name":                     {Name: "../agents", Description: "d", Files: map[string]string{"blueprint.yaml": lamps}},
		"say in description":                            {Name: "lights", Files: map[string]string{"blueprint.yaml": lamps}},
		"there is no blueprints/lights/stacks/hub.yaml": {Name: "lights", Description: "d", Files: map[string]string{"blueprint.yaml": lamps}},
		"not \"../../agents/coder/prompt.md\"":          {Name: "lights", Description: "d", Files: map[string]string{"../../agents/coder/prompt.md": "x"}},
		"gifts":                                         {Name: "lights", Description: "d", Files: map[string]string{"blueprint.yaml": "gifts: 1\n", "stacks/hub.yaml": hub}},
	} {
		if _, err := propose(a); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}
