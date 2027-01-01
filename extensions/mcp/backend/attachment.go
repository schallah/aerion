package backend

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/hkdb/aerion/extensions/mcp/protocol"
	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
	"golang.org/x/text/encoding/charmap"
)

// maxAttachment is the largest attachment handed to an agent, in bytes.
const maxAttachment = 20 << 20

var errAttachmentSize = fmt.Errorf("the attachment is larger than %d MB; the user can open it in Aerion", maxAttachment>>20)

type attachmentArgs struct {
	MessageID string `json:"message_id"`
	Filename  string `json:"filename"`
}

type attachmentHeader struct {
	attachmentInfo
	Note string `json:"note,omitempty"`
}

func (m *mailbox) getAttachment(ctx context.Context, args attachmentArgs) (any, error) {
	// The attachments are known once the text has been loaded.
	msg, err := m.fullMessage(args.MessageID)
	if err != nil {
		return nil, err
	}
	if msg.Encrypted {
		return nil, errors.New("the message is encrypted; its attachments can only be opened in Aerion")
	}
	attachments, err := m.core.Mail().ListAttachments(msg.ID)
	if err != nil {
		return nil, err
	}
	att, sameName, err := findAttachment(attachments, args.Filename)
	if err != nil {
		return nil, err
	}
	content, err := m.core.Mail().ReadAttachment(ctx, msg.ID, att.Filename)
	if err != nil {
		return nil, err
	}
	if len(content) > maxAttachment {
		return nil, errAttachmentSize
	}

	mimeType := contentType(att.Filename, att.MIMEType, content)
	info := attachmentHeader{attachmentInfo: attachmentInfo{
		Filename: att.Filename, ContentType: mimeType, Size: int64(len(content)), Inline: att.IsInline,
	}}
	if sameName > 1 {
		info.Note = fmt.Sprintf("The message has %d attachments with this name. Only this one, the first, can be read.", sameName)
	}
	uri := "aerion://attachment/" + url.PathEscape(msg.ID) + "/" + url.PathEscape(att.Filename)
	return attachmentResult(info, uri, content)
}

// findAttachment picks an attachment by name and tells how many share that
// name, because an agent can only ask for it by name.
func findAttachment(attachments []coreapi.Attachment, filename string) (found coreapi.Attachment, count int, err error) {
	for _, att := range attachments {
		if att.Filename != filename {
			continue
		}
		if count == 0 {
			found = att
		}
		count++
	}
	if count == 0 {
		return found, 0, errors.New("the message has no attachment with this filename; see get_message")
	}
	// Agents tend to save files and work with them. Programs stay out.
	if found.Dangerous {
		return found, 0, errors.New("this file type can run programs and is not handed to agents")
	}
	if found.Size > maxAttachment {
		return found, 0, errAttachmentSize
	}
	return found, count, nil
}

// contentType determines what a file really is. Senders often declare
// application/octet-stream, and a wrong image type makes AI models reject it.
func contentType(filename, declared string, content []byte) string {
	sniffed, _, _ := mime.ParseMediaType(http.DetectContentType(content))
	if sniffed == "application/pdf" || strings.HasPrefix(sniffed, "image/") {
		return sniffed
	}
	declared, _, _ = mime.ParseMediaType(declared)
	if declared != "" && declared != "application/octet-stream" {
		return declared
	}
	byName, _, _ := mime.ParseMediaType(mime.TypeByExtension(filepath.Ext(filename)))
	if byName != "" {
		return byName
	}
	return "application/octet-stream"
}

// attachmentResult describes the file in a first block and adds its
// content in the form an AI model can use best.
func attachmentResult(info attachmentHeader, uri string, content []byte) (any, error) {
	block := protocol.FileContent(uri, info.ContentType, content)
	switch info.ContentType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		block = protocol.ImageContent(info.ContentType, content)
	default:
		if text, ok := attachmentText(info.ContentType, content); ok {
			block = protocol.TextContent(text)
		}
	}
	header, err := protocol.JSONContent(info)
	if err != nil {
		return nil, err
	}
	return []protocol.Content{header, block}, nil
}

// attachmentText returns the text of a text file. Files too long for the
// agent's context are left to be handed over as a file.
func attachmentText(mimeType string, content []byte) (string, bool) {
	switch mimeType {
	case "application/json", "application/xml", "application/csv", "application/ics":
	default:
		if !strings.HasPrefix(mimeType, "text/") {
			return "", false
		}
	}
	if bytes.IndexByte(content, 0) >= 0 {
		return "", false // UTF-16 or not text at all
	}
	content = bytes.TrimPrefix(content, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(content) {
		// Without a declared charset this is nearly always Windows-1252,
		// for example a CSV file saved by Excel.
		decoded, err := charmap.Windows1252.NewDecoder().Bytes(content)
		if err != nil {
			return "", false
		}
		content = decoded
	}
	text := strings.ReplaceAll(string(content), "\r\n", "\n")
	return text, text != "" && utf8.RuneCountInString(text) <= maxBody
}
