package basispoints

import (
	"encoding/json"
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

func wrappedNativeItem(code string) object {
	return object{"type": "function_call", "name": "run_officejs", "id": "fc_fixture", "call_id": "call_fixture",
		"arguments": object{"code": code}}
}
