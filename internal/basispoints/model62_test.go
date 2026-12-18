package basispoints

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGPT62RequestEfforts(t *testing.T) {
	for _, model := range []string{"gpt-6.2-astra", "gpt-6.2-sol"} {
		for _, tc := range []struct{ requested, want string }{
			{"", "medium"}, {"low", "low"}, {"medium", "medium"}, {"high", "high"},
			{"xhigh", "xhigh"},
			{"none", "low"}, {"minimal", "low"}, {"extra-high", "xhigh"},
			{"extra_high", "xhigh"}, {"x-high", "xhigh"},
		} {
			t.Run(model+"/"+tc.requested, func(t *testing.T) {
				raw, _ := json.Marshal(object{"model": model, "input": "fixture", "reasoning": object{"effort": tc.requested}})
				prepared, bridge, err := Prepare(raw, "fixture", nil)
				if err != nil {
					t.Fatal(err)
				}
				var body object
				if err := decode(prepared, &body); err != nil {
					t.Fatal(err)
				}
				if body["model"] != model || body["model_selection"] != "explicit" || body["reasoning_effort"] != tc.want || bridge.Effort != tc.want || bridge.RequestedEffort != tc.requested {
					t.Fatal("model or requested effort was lost in translation")
				}
			})
		}
		for _, effort := range []string{"ultra", "automatic", "bad"} {
			raw, _ := json.Marshal(object{"model": model, "input": "fixture", "reasoning": object{"effort": effort}})
			if _, _, err := Prepare(raw, "fixture", nil); err == nil {
				t.Fatal("unsupported GPT-6.2 effort silently accepted", effort)
			}
		}
	}
}

func TestRequestRejectsEffectiveMaxEffort(t *testing.T) {
	history := []any{
		object{"type": "message", "role": "user", "content": "fixture"},
		object{"type": "configuration_update", "reasoning": object{"effort": " mAx "}},
	}
	newerHistory := append(append([]any(nil), history...), object{
		"type": "configuration_update", "reasoning": object{"effort": "high"},
	})
	for _, model := range []string{"gpt-6.2-astra", "gpt-6.2-sol", "gpt-6-astra", "unknown-model"} {
		for _, tc := range []struct {
			name   string
			input  any
			fields object
			want   string
		}{
			{"top-level", "fixture", object{"reasoning_effort": "max", "reasoning": object{"summary": "auto"}}, ""},
			{"nested", "fixture", object{"reasoning_effort": "low", "reasoning": object{"effort": " MAX "}}, ""},
			{"history", history, nil, ""},
			{"overridden history", history, object{"reasoning_effort": "high", "reasoning": object{"summary": "auto"}}, "high"},
			{"newer history", newerHistory, nil, "high"},
			{"nested precedence", "fixture", object{"reasoning_effort": "max", "reasoning": object{"effort": "medium"}}, "medium"},
		} {
			t.Run(model+"/"+tc.name, func(t *testing.T) {
				body := object{"model": model, "input": tc.input}
				for key, value := range tc.fields {
					body[key] = value
				}
				raw, _ := json.Marshal(body)
				prepared, bridge, err := Prepare(raw, "fixture", nil)
				if tc.want == "" {
					if err == nil || !strings.Contains(err.Error(), "unsupported") || prepared != nil || bridge != nil {
						t.Fatalf("effective max did not give a local request error: %v", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				var out object
				if err := decode(prepared, &out); err != nil {
					t.Fatal(err)
				}
				if bridge.Effort != tc.want || out["reasoning_effort"] != tc.want || strings.Contains(string(prepared), "configuration_update") {
					t.Fatalf("prepared effort = %v and bridge effort = %q, want %q", out["reasoning_effort"], bridge.Effort, tc.want)
				}
			})
		}
	}
}

func TestGPT62EffortInputPrecedence(t *testing.T) {
	for _, tc := range []struct {
		fields object
		want   string
	}{
		{object{"reasoning_effort": "high"}, "high"},
		{object{"reasoning_effort": "high", "reasoning": object{"summary": "auto"}}, "high"},
		{object{"reasoning_effort": "high", "reasoning": object{"effort": nil, "summary": "auto"}}, "high"},
		{object{"reasoning_effort": "high", "reasoning": object{"effort": "medium"}}, "medium"},
		{object{"reasoning_effort": "ultra", "reasoning": object{"summary": "auto"}}, ""},
	} {
		body := object{"model": "gpt-6.2-sol", "input": "fixture"}
		for k, v := range tc.fields {
			body[k] = v
		}
		raw, _ := json.Marshal(body)
		prepared, b, err := Prepare(raw, "fixture", nil)
		if tc.want == "" {
			if err == nil || !strings.Contains(err.Error(), "ultra") {
				t.Fatalf("unsupported effort was not rejected: %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		var out object
		if err := decode(prepared, &out); err != nil {
			t.Fatal(err)
		}
		if b.RequestedEffort != tc.want || b.Effort != tc.want || out["reasoning_effort"] != tc.want {
			t.Fatalf("effort precedence changed: requested %q, bridge effort %q, wire %v, want %q", b.RequestedEffort, b.Effort, out["reasoning_effort"], tc.want)
		}
	}
}

func TestLegacyAndUnknownModelEffortsUnchanged(t *testing.T) {
	for _, model := range []string{"gpt-6-astra", "gpt-6.1-sol", "unknown-model", "gpt-6.2-sol-preview"} {
		raw, _ := json.Marshal(object{"model": model, "input": "fixture", "reasoning": object{"effort": "ultra"}})
		prepared, b, err := Prepare(raw, "fixture", nil)
		if err != nil {
			t.Fatal("model unexpectedly rejected by a local catalog", err)
		}
		var out object
		if err := decode(prepared, &out); err != nil {
			t.Fatal(err)
		}
		if b.Effort != "xhigh" || out["model"] != model || out["reasoning_effort"] != "xhigh" {
			t.Fatal("legacy mapping changed")
		}
	}
}
