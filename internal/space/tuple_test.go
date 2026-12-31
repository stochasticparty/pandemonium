package space

import (
	"encoding/json"
	"testing"
)

func TestTuplesKeepTheStoredShape(t *testing.T) {
	raw, err := (&Tuple{V: 1, Type: "revise", By: Actor{Owner: "ana", Name: "Ana"}, Plan: "p", After: []string{"p"}, Decisions: []string{}}).encode()
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if list, ok := fields["decisions"].([]any); !ok || len(list) != 0 {
		t.Error("an empty list is not the same as no list")
	}
	if agent, set := fields["by"].(map[string]any)["agent"]; !set || agent != nil {
		t.Error("a developer acting without an agent is stored as null")
	}
	if _, set := fields["goal"]; set {
		t.Error("fields that were not given stay out")
	}
}
