package basispoints

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"testing"
)

func TestTranslateToolCallWrapper(t *testing.T) {
	_, bridge, err := Prepare([]byte(`{"model":"test","input":"fixture","tools":[
		{"type":"function","name":"lookup"},
		{"type":"function","name":"weather"},
		{"type":"custom","name":"note"},
		{"type":"namespace","name":"functions","tools":[{"type":"function","name":"weather"}]}
	]}`), "fixture", nil)
	if err != nil {
		t.Fatal(err)
	}
	nested, err := json.Marshal(object{"name": "run_officejs", "arguments": object{
		"code": "Call:\n```json\n" + `{"name":"lookup","arguments":{"city":"Nanjing"}}` + "\n```",
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, code, tool, namespace, field, value string
	}{
		{"host prefix", `functions.lookup({"city":"Nanjing"})`, "lookup", "", "arguments", `{"city":"Nanjing"}`},
		{"catalog exact match", `await functions.weather ({"city":"Nanjing"}); `, "weather", "functions", "arguments", `{"city":"Nanjing"}`},
		{"without prefix", `return weather({"city":"Nanjing"})`, "weather", "", "arguments", `{"city":"Nanjing"}`},
		{"argument fields", `lookup({"name":"weather","arguments":{"city":"Nanjing"}})`, "lookup", "", "arguments", `{"arguments":{"city":"Nanjing"},"name":"weather"}`},
		{"quoted syntax", `lookup({"city":"Nanjing ) ; lookup({})","count":9007199254740993})`, "lookup", "", "arguments", `{"city":"Nanjing ) ; lookup({})","count":9007199254740993}`},
		{"custom envelope", `functions.note({"name":"note","input":"fixture"})`, "note", "", "input", "fixture"},
		{"plain envelope", `{"name":"lookup","arguments":{"city":"Nanjing"}}`, "lookup", "", "arguments", `{"city":"Nanjing"}`},
		{"prose envelope", `Call: {"tool":"lookup","args":{"city":"Nanjing"}}`, "lookup", "", "arguments", `{"city":"Nanjing"}`},
		{"nested fenced envelope", string(nested), "lookup", "", "arguments", `{"city":"Nanjing"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item, err := bridge.translateCall(wrappedNativeItem(tc.code))
			if err != nil {
				t.Fatal(err)
			}
			if item["name"] != tc.tool || text(item["namespace"]) != tc.namespace || item[tc.field] != tc.value {
				t.Fatalf("translated call = %v, want tool %q in namespace %q with %s %s", item, tc.tool, tc.namespace, tc.field, tc.value)
			}
		})
	}
}

func TestRejectsInexactToolCallWrapper(t *testing.T) {
	_, bridge, err := Prepare([]byte(`{"model":"test","input":"fixture","tools":[
		{"type":"function","name":"lookup"},{"type":"custom","name":"note"},{"type":"custom","name":"patch"}
	]}`), "fixture", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, code string }{
		{"missing closing parenthesis", `functions.lookup({"name":"lookup","arguments":{}}`},
		{"missing closing brace", `functions.lookup({"city":"Nanjing")`},
		{"multiple calls", `functions.lookup({"name":"lookup","arguments":{}}); functions.lookup({})`},
		{"additional undeclared call", `functions.lookup({"name":"lookup","arguments":{}}); functions.other({})`},
		{"additional argument", `functions.lookup({"name":"lookup","arguments":{}}, {})`},
		{"trailing code", `functions.lookup({"name":"lookup","arguments":{}}) && true`},
		{"prefix code", `if (true) functions.lookup({"name":"lookup","arguments":{}})`},
		{"unknown tool", `functions.other({"name":"lookup","arguments":{}})`},
		{"array argument", `functions.lookup([{"name":"lookup","arguments":{}}])`},
		{"conflicting custom tool", `functions.note({"name":"patch","input":"fixture"})`},
		{"ambiguous custom envelope", `functions.note({"name":"note","tool":"patch","input":"fixture"})`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if item, err := bridge.translateCall(wrappedNativeItem(tc.code)); err == nil || item != nil {
				t.Fatalf("invalid expression translated to %v with error %v", item, err)
			}
		})
	}
}

func TestLogsRejectedNativeTool(t *testing.T) {
	_, bridge, err := Prepare([]byte(`{"model":"test","input":"fixture","tools":[{"type":"function","name":"lookup"}]}`), "fixture", nil)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)
	err = bridge.translateResponse(object{"output": []any{
		object{"type": "function_call", "name": "apply_patch", "call_id": "call_1", "arguments": "{}"},
	}})
	if err == nil {
		t.Fatal("expected error for undeclared native tool")
	}
	var unsupported *UnsupportedNativeToolError
	if !errors.As(err, &unsupported) || unsupported.Name != "apply_patch" || unsupported.Type != "function_call" {
		t.Fatalf("error = %v, want typed unsupported native tool error", err)
	}
	if !strings.Contains(err.Error(), `"apply_patch"`) || !strings.Contains(err.Error(), `type="function_call"`) {
		t.Fatalf("error = %v, want tool name and type", err)
	}
	logged := buf.String()
	for _, want := range []string{`name="apply_patch"`, `type="function_call"`, `call_id="call_1"`, `catalog=["lookup"]`, "rejected unsupported upstream tool"} {
		if !strings.Contains(logged, want) {
			t.Fatalf("log = %q, missing %q", logged, want)
		}
	}
}

func TestLogsTranslationFailureEscapesAndBounds(t *testing.T) {
	tools := make([]any, 0, 40)
	tools = append(tools, object{"type": "function", "name": "bad\nname"})
	for i := 0; i < 40; i++ {
		tools = append(tools, object{"type": "function", "name": strings.Repeat("t", 60) + string(rune('a'+i%26)) + string(rune('a'+i/26))})
	}
	raw, _ := json.Marshal(object{"model": "test", "input": "fixture", "tools": tools})
	_, bridge, err := Prepare(raw, "fixture", nil)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)
	longName := "line1\nline2" + strings.Repeat("x", 400)
	err = bridge.translateResponse(object{"output": []any{
		object{"type": "function_call", "name": longName, "call_id": "call\n2", "arguments": "{}"},
	}})
	if err == nil {
		t.Fatal("expected error for undeclared native tool")
	}
	logged := buf.String()
	if strings.Count(logged, "\n") != 1 || !strings.HasSuffix(logged, "\n") {
		t.Fatalf("log injected raw newline: %q", logged)
	}
	if len(logged) > 2048 {
		t.Fatalf("log too large (%d bytes)", len(logged))
	}
	if !strings.Contains(logged, "(+") || !strings.Contains(logged, "…") {
		t.Fatalf("log missing truncation markers: %q", logged)
	}
	if !strings.Contains(logged, `name="line1\nline2`) || strings.Contains(logged, longName) {
		t.Fatalf("tool name not escaped or bounded: %q", logged)
	}
}

func TestPromptForbidsConnectorToolsAndReportsRemovedHosted(t *testing.T) {
	raw, _ := json.Marshal(object{
		"model": "test", "input": "fixture",
		"tools": []any{object{"type": "function", "name": "exec"}},
	})
	options := PrepareOptions{RemovedServerTools: []string{"web_search", "image_generation"}}
	prepared, bridge, err := PrepareWithOptions(raw, "fixture", nil, options)
	if err != nil {
		t.Fatal(err)
	}
	var body object
	if err := decode(prepared, &body); err != nil {
		t.Fatal(err)
	}
	var protocol strings.Builder
	for _, raw := range body["input"].([]any) {
		item, _ := raw.(object)
		if text(item["role"]) == "developer" {
			for _, part := range item["content"].([]any) {
				protocol.WriteString(text(part.(object)["text"]))
			}
		}
	}
	for _, want := range []string{"list_connectors", "connector", "web search", "image generation"} {
		if !strings.Contains(protocol.String(), want) {
			t.Fatalf("protocol missing %q: %s", want, protocol.String())
		}
	}
	if strings.Contains(protocol.String(), "web_search") {
		t.Fatalf("protocol leaked raw hosted tool identifier: %s", protocol.String())
	}
	if len(bridge.Warnings) == 0 {
		t.Fatal("removed hosted tools warning missing")
	}
	// Without a catalog the same prohibition must still be explicit.
	prepared, _, err = PrepareWithOptions([]byte(`{"model":"test","input":"fixture"}`), "fixture", nil, PrepareOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var plain object
	if err := decode(prepared, &plain); err != nil {
		t.Fatal(err)
	}
	var first object
	for _, raw := range plain["input"].([]any) {
		item, _ := raw.(object)
		if text(item["role"]) == "developer" {
			first = item
			break
		}
	}
	if first == nil {
		t.Fatal("missing developer protocol message")
	}
	texts := first["content"].([]any)
	if !strings.Contains(text(texts[0].(object)["text"]), "list_connectors") {
		t.Fatalf("no-catalog protocol missing connector prohibition: %v", texts)
	}
}

func wrappedNativeItem(code string) object {
	return object{"type": "function_call", "name": "run_officejs", "id": "fc_fixture", "call_id": "call_fixture",
		"arguments": object{"code": code}}
}
