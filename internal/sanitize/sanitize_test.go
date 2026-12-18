package sanitize

import (
	"encoding/json"
	"reflect"
	"testing"
)

func body(t *testing.T, tools ...any) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"model":  "gpt-6-astra",
		"stream": true,
		"input": []any{map[string]any{
			"type": "message", "role": "user",
			"content": []any{map[string]any{"type": "input_text", "text": "hi"}},
		}},
		"tools": tools,
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return raw
}

func toolNames(t *testing.T, raw []byte) []string {
	t.Helper()
	var doc struct {
		Tools []struct {
			Type string `json:"type"`
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	out := make([]string, 0, len(doc.Tools))
	for _, tl := range doc.Tools {
		if tl.Name != "" {
			out = append(out, tl.Name)
		} else {
			out = append(out, tl.Type)
		}
	}
	return out
}

// Codex advertises web_search with external_web_access set by default. Dropping
// it is the whole reason this package exists.
func TestStripsCodexDefaultWebSearch(t *testing.T) {
	raw := body(t,
		map[string]any{"type": "function", "name": "shell_command", "description": "run"},
		map[string]any{"type": "web_search", "external_web_access": true},
	)
	out, report, err := Apply(raw)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(report.RemovedServerTools) != 1 || report.RemovedServerTools[0] != "web_search" {
		t.Fatalf("expected web_search removed, got %v", report.RemovedServerTools)
	}
	names := toolNames(t, out)
	if len(names) != 1 || names[0] != "shell_command" {
		t.Fatalf("expected only shell_command to survive, got %v", names)
	}
}

// Client-side tools are the point of the bridge; they must never be dropped.
func TestKeepsClientTools(t *testing.T) {
	raw := body(t,
		map[string]any{"type": "function", "name": "apply_patch", "description": "patch"},
		map[string]any{"type": "namespace", "name": "mcp__codex_apps__gmail"},
		map[string]any{"type": "function", "name": "update_plan"},
	)
	out, report, err := Apply(raw)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !report.Empty() {
		t.Fatalf("expected no removals, got %v", report.RemovedServerTools)
	}
	names := toolNames(t, out)
	want := []string{"apply_patch", "mcp__codex_apps__gmail", "update_plan"}
	if len(names) != len(want) {
		t.Fatalf("tool count changed: got %v want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("tool order/content changed: got %v want %v", names, want)
		}
	}
}

func TestStripsImageGeneration(t *testing.T) {
	raw := body(t,
		map[string]any{"type": "function", "name": "shell"},
		map[string]any{"type": "image_generation"},
	)
	_, report, err := Apply(raw)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(report.RemovedServerTools) != 1 || report.RemovedServerTools[0] != "image_generation" {
		t.Fatalf("got %v", report.RemovedServerTools)
	}
}

// An empty tools array is rejected upstream, so the key must go entirely.
func TestRemovesToolsKeyWhenEverythingIsStripped(t *testing.T) {
	raw := body(t, map[string]any{"type": "web_search", "external_web_access": true})
	out, _, err := Apply(raw)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, present := doc["tools"]; present {
		t.Fatalf("tools key should be absent when empty, body=%s", out)
	}
}

// tool_choice naming a removed tool would 400 upstream.
func TestRewritesToolChoiceNamingRemovedTool(t *testing.T) {
	raw := body(t, map[string]any{"type": "function", "name": "shell"})
	withChoice, err := setChoice(raw, map[string]any{"type": "web_search"})
	if err != nil {
		t.Fatalf("setChoice: %v", err)
	}
	out, report, err := Apply(withChoice)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if report.ForcedToolChoice != "auto" {
		t.Fatalf("expected tool_choice forced to auto, got %q", report.ForcedToolChoice)
	}
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if doc["tool_choice"] != "auto" {
		t.Fatalf("tool_choice = %v, want auto", doc["tool_choice"])
	}
}

func TestLeavesValidToolChoiceAlone(t *testing.T) {
	raw := body(t, map[string]any{"type": "function", "name": "shell"})
	withChoice, err := setChoice(raw, map[string]any{"type": "function", "name": "shell"})
	if err != nil {
		t.Fatalf("setChoice: %v", err)
	}
	_, report, err := Apply(withChoice)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if report.ForcedToolChoice != "" {
		t.Fatalf("tool_choice should be untouched, got %q", report.ForcedToolChoice)
	}
}

func TestToolChoiceUsesExactHostedType(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kind  string
		tool  string
		tools bool
		auto  bool
	}{
		{"client function substring", "function", "local_web_search", true, false},
		{"client function exact name", "function", "web_search", true, false},
		{"client custom exact name", "custom", "image_generation", true, false},
		{"client namespace exact name", "namespace", "file_search", true, false},
		{"unknown type", "web_search_local", "web_search", true, false},
		{"legacy name substring", "", "local_image_generation", true, false},
		{"legacy exact hosted name", "", "image_generation", true, true},
		{"versioned hosted type", " WEB_SEARCH_PREVIEW_2025_03_11 ", "ignored", true, true},
		{"hosted choice alone", "web_search", "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(`{"model":"test","input":"fixture"}`)
			if tc.tools {
				raw = body(t,
					map[string]any{"type": "function", "name": "web_search"},
					map[string]any{"type": "web_search"},
				)
			}
			choice := map[string]any{}
			if tc.kind != "" {
				choice["type"] = tc.kind
			}
			if tc.tool != "" {
				choice["name"] = tc.tool
			}
			raw, err := setChoice(raw, choice)
			if err != nil {
				t.Fatal(err)
			}
			out, report, err := Apply(raw)
			if err != nil {
				t.Fatal(err)
			}
			var doc map[string]any
			if err := json.Unmarshal(out, &doc); err != nil {
				t.Fatal(err)
			}
			var want any = choice
			forced := ""
			if tc.auto {
				want, forced = "auto", "auto"
			}
			if !reflect.DeepEqual(doc["tool_choice"], want) || report.ForcedToolChoice != forced {
				t.Fatalf("tool_choice = %v, forced = %q, want %v and %q", doc["tool_choice"], report.ForcedToolChoice, want, forced)
			}
			if tc.tools {
				var kept struct {
					Tools []struct{ Type, Name string }
				}
				if err := json.Unmarshal(out, &kept); err != nil {
					t.Fatal(err)
				}
				if len(kept.Tools) != 1 || kept.Tools[0].Type != "function" || kept.Tools[0].Name != "web_search" {
					t.Fatalf("expected the client function named web_search to remain: %s", out)
				}
			}
		})
	}
}

func TestNoToolsKeyIsUntouched(t *testing.T) {
	raw := []byte(`{"model":"gpt-6-astra","stream":true,"input":"hello"}`)
	out, report, err := Apply(raw)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !report.Empty() {
		t.Fatalf("unexpected report: %v", report)
	}
	if string(out) != string(raw) {
		t.Fatalf("body changed:\n got %s\nwant %s", out, raw)
	}
}

func TestRejectsInvalidJSON(t *testing.T) {
	if _, _, err := Apply([]byte(`{not json`)); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func setChoice(raw []byte, choice map[string]any) ([]byte, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	doc["tool_choice"] = choice
	return json.Marshal(doc)
}
