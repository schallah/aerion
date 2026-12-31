package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// talk sends the lines to a server and returns its answers keyed by raw ID.
func talk(t *testing.T, call Caller, lines ...string) map[string]map[string]any {
	t.Helper()
	var out strings.Builder
	if err := Serve(context.Background(), strings.NewReader(strings.Join(lines, "\n")), &out, "1.2.3", call); err != nil {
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
		if tool == ToolGetMessage {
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

func TestToolDefinitions(t *testing.T) {
	seen := map[string]bool{}
	for _, tool := range Tools() {
		if seen[tool.Name] {
			t.Errorf("%s is defined twice", tool.Name)
		}
		seen[tool.Name] = true
		if strings.Contains(tool.Name, "send") || strings.Contains(tool.Name, "delete") {
			t.Errorf("%s: agents must not send or permanently delete mail", tool.Name)
		}
		if tool.Organize && tool.Annotations.ReadOnlyHint {
			t.Errorf("%s changes mail but claims to be read-only", tool.Name)
		}
		properties := tool.InputSchema["properties"].(map[string]any)
		required, _ := tool.InputSchema["required"].([]string)
		for _, name := range required {
			if _, ok := properties[name]; !ok {
				t.Errorf("%s requires undefined parameter %s", tool.Name, name)
			}
		}
	}
}
