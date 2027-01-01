package protocol

// Content is one block of a tool result. A handler returns []Content when
// JSON text is not enough, such as for the attachment of a message.
type Content struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	Data     []byte    `json:"data,omitempty"` // base64 in JSON
	MIMEType string    `json:"mimeType,omitempty"`
	Resource *Resource `json:"resource,omitempty"`
}

// Resource is a file embedded in a result.
type Resource struct {
	URI      string `json:"uri"`
	MIMEType string `json:"mimeType,omitempty"`
	Blob     []byte `json:"blob"` // base64 in JSON
}

// TextContent is a block of plain text.
func TextContent(text string) Content {
	return Content{Type: "text", Text: text}
}

// ImageContent is a picture the model can look at.
func ImageContent(mimeType string, data []byte) Content {
	return Content{Type: "image", Data: data, MIMEType: mimeType}
}

// FileContent is any other file. What an agent can do with it depends on the
// agent; Claude Code, for example, saves it and reads it from there.
func FileContent(uri, mimeType string, data []byte) Content {
	return Content{Type: "resource", Resource: &Resource{URI: uri, MIMEType: mimeType, Blob: data}}
}

// JSONContent is a block of text holding value as JSON.
func JSONContent(value any) (Content, error) {
	data, err := encode(value)
	if err != nil {
		return Content{}, err
	}
	return TextContent(string(data)), nil
}

// toContent turns the result of a handler into content blocks.
func toContent(result any) ([]Content, error) {
	if blocks, ok := result.([]Content); ok {
		return blocks, nil
	}
	block, err := JSONContent(result)
	if err != nil {
		return nil, err
	}
	return []Content{block}, nil
}
