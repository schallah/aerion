package protocol

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

var testTools = []Tool{{Name: "list_folders"}, {Name: "get_message"}, {Name: "trash_messages"}}

// testList offers only the first tool, as if the user allowed no more.
func testList(context.Context) ([]Tool, error) { return testTools[:1], nil }

// talk sends the lines to a server and returns its answers keyed by raw ID.
func talk(t *testing.T, call Caller, lines ...string) map[string]map[string]any {
	t.Helper()
	var out strings.Builder
	options := Options{Name: "test", Version: "1.2.3", Instructions: "help", Tools: testTools, List: testList, Call: call}
	if err := Serve(context.Background(), strings.NewReader(strings.Join(lines, "\n")), &out, options); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	answers := map[string]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var answer map[string]any
		if err := json.Unmarshal([]byte(line), &answer); err != nil {
			t.Fatalf("answer is not one JSON object per line: %q", line)
		}
		id, _ := json.Marshal(answer["id"])
		answers[string(id)] = answer
	}
	return answers
}

func noCall(context.Context, string, json.RawMessage) ([]Content, error) {
	return nil, errors.New("must not be called")
}

func TestInitializeNegotiatesVersion(t *testing.T) {
	for requested, want := range map[string]string{
		"2025-06-18": "2025-06-18",
		"2024-11-05": "2024-11-05",
		"1999-01-01": protocolVersions[0],
	} {
		answers := talk(t, noCall,
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+requested+`"}}`,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
		if len(answers) != 1 {
			t.Fatalf("a notification must not be answered: %v", answers)
		}
		result := answers["1"]["result"].(map[string]any)
		if result["protocolVersion"] != want {
			t.Errorf("requested %s: got %v, want %s", requested, result["protocolVersion"], want)
		}
		if result["instructions"] == "" {
			t.Error("instructions are missing")
		}
	}
}

func TestProtocolErrors(t *testing.T) {
	cases := []struct {
		name, line, id string
		code           float64
	}{
		{"invalid JSON", `{"jsonrpc":`, "null", codeParseError},
		{"batch", `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, "null", codeInvalidRequest},
		{"unknown method", `{"jsonrpc":"2.0","id":"x","method":"resources/list"}`, `"x"`, codeMethodNotFound},
		{"unknown tool", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"send_message"}}`, "2", codeInvalidParams},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rpcErr, _ := talk(t, noCall, tc.line)[tc.id]["error"].(map[string]any)
			if rpcErr["code"] != tc.code {
				t.Errorf("error = %v, want code %v", rpcErr, tc.code)
			}
		})
	}
}

func TestToolCall(t *testing.T) {
	call := func(_ context.Context, tool string, arguments json.RawMessage) ([]Content, error) {
		if tool == "get_message" {
			return nil, errors.New("unknown message ID")
		}
		return []Content{TextContent(`{"got":` + string(arguments) + `}`)}, nil
	}
	answers := talk(t, call,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_folders","arguments":{"account_id":"a"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_message","arguments":{}}}`)

	content := func(id string) (string, bool) {
		result := answers[id]["result"].(map[string]any)
		first := result["content"].([]any)[0].(map[string]any)
		return first["text"].(string), result["isError"].(bool)
	}
	if text, isError := content("1"); text != `{"got":{"account_id":"a"}}` || isError {
		t.Errorf("result = %q, isError %v", text, isError)
	}
	if text, isError := content("2"); text != "unknown message ID" || !isError {
		t.Errorf("a failed call must be a tool error the agent can read: %q, isError %v", text, isError)
	}
}

// The shapes are fixed by the MCP specification.
func TestContentJSON(t *testing.T) {
	for want, block := range map[string]Content{
		`{"type":"text","text":"a"}`:                                                                     TextContent("a"),
		`{"type":"image","data":"AQI=","mimeType":"image/png"}`:                                          ImageContent("image/png", []byte{1, 2}),
		`{"type":"resource","resource":{"uri":"aerion://x","mimeType":"application/pdf","blob":"AQI="}}`: FileContent("aerion://x", "application/pdf", []byte{1, 2}),
	} {
		if got, err := encode(block); err != nil || string(got) != want {
			t.Errorf("got %s, %v, want %s", got, err, want)
		}
	}
}

func TestToolsList(t *testing.T) {
	for name, tc := range map[string]struct {
		list Lister
		want int
	}{
		"allowed tools":   {testList, 1},
		"nothing allowed": {func(context.Context) ([]Tool, error) { return nil, nil }, 0},
		"app not running": {func(context.Context) ([]Tool, error) { return nil, ErrUnavailable }, len(testTools)},
	} {
		var out strings.Builder
		in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
		if err := Serve(context.Background(), in, &out, Options{Tools: testTools, List: tc.list, Call: noCall}); err != nil {
			t.Fatal(err)
		}
		var answer struct{ Result struct{ Tools []Tool } }
		if err := json.Unmarshal([]byte(out.String()), &answer); err != nil {
			t.Fatal(err)
		}
		if answer.Result.Tools == nil || len(answer.Result.Tools) != tc.want {
			t.Errorf("%s: %s", name, out.String())
		}
	}
}
