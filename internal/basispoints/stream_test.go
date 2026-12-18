package basispoints

import (
	"io"
	"strings"
	"testing"
)

func TestCompletionRequiresTerminalResponse(t *testing.T) {
	const tool = `{"type":"function_call","name":"lookup","id":"fc_fixture","call_id":"call_fixture","arguments":"{}"}`
	const pending = "data: " + `{"type":"response.output_item.done","item":` + tool + "}" + "\n\n"
	for _, request := range []struct{ name, config string }{
		{"text", ""},
		{"structured", `,"text":{"format":{"type":"json_object"}}`},
	} {
		t.Run(request.name, func(t *testing.T) {
			_, bridge, err := Prepare([]byte(`{"model":"test","input":"fixture","tools":[{"type":"function","name":"lookup"}]`+request.config+"}"), "fixture", nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				name, events, response string
				success                bool
			}{
				{"missing response", "", "", false},
				{"pending tool missing response", pending, "", false},
				{"pending tool null response", pending, `,"response":null`, false},
				{"pending tool malformed response", pending, `,"response":[]`, false},
				{"pending tool omitted from response", pending, `,"response":{"output":[]}`, false},
				{"pending tool confirmed", pending, `,"response":{"output":[` + tool + `]}`, true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					upstream := tc.events + "event: response.completed\ndata: {\"type\":\"response.completed\"" + tc.response + "}\n\n"
					stream := bridge.Stream(io.NopCloser(strings.NewReader(upstream)))
					defer stream.Close()
					data, err := io.ReadAll(stream)
					if err != nil {
						t.Fatal(err)
					}
					got := string(data)
					if tc.success {
						if strings.Count(got, "event: response.output_item.done\n") != 1 ||
							!strings.Contains(got, "event: response.completed\n") ||
							strings.Contains(got, "event: response.failed\n") {
							t.Fatalf("expected confirmed tool and completion, got %s", got)
						}
					} else if !strings.HasPrefix(got, "event: response.failed\n") ||
						!strings.Contains(got, `"code":"basispoints_protocol_error"`) ||
						strings.Contains(got, "event: response.completed\n") ||
						strings.Contains(got, "call_fixture") {
						t.Fatalf("expected only a protocol failure, got %s", got)
					}
				})
			}
		})
	}
}
