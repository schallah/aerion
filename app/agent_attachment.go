package app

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

	"github.com/hkdb/aerion/internal/email"
	"github.com/hkdb/aerion/internal/mcp"
	"github.com/hkdb/aerion/internal/message"
	"golang.org/x/text/encoding/charmap"
)

// agentMaxAttachment is the largest attachment handed to an agent, in bytes.
const agentMaxAttachment = 20 << 20

type agentAttachmentArgs struct {
	MessageID string `json:"message_id"`
	Filename  string `json:"filename"`
}

type agentAttachmentInfo struct {
	agentAttachment
	Note string `json:"note,omitempty"`
}

func (a *App) agentGetAttachment(ctx context.Context, args agentAttachmentArgs) (any, error) {
	msg, err := a.agentResolveMessage(args.MessageID)
	if err != nil {
		return nil, err
	}
	if msg.SMIMEEncrypted || msg.PGPEncrypted {
		return nil, errors.New("the message is encrypted; its attachments can only be opened in Aerion")
	}
	attachments, err := a.attachmentStore.GetByMessage(msg.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to list attachments: %w", err)
	}
	att, sameName, err := findAgentAttachment(attachments, args.Filename)
	if err != nil {
		return nil, err
	}

	raw, err := a.syncEngine.FetchRawMessage(ctx, msg.AccountID, msg.FolderID, msg.UID)
	if err != nil {
		return nil, fmt.Errorf("failed to download the attachment from the mail server: %w", err)
	}
	content, err := email.NewAttachmentDownloader(a.paths.AttachmentsPath()).ExtractAttachmentContent(raw, att.Filename)
	if err != nil {
		return nil, fmt.Errorf("failed to extract the attachment: %w", err)
	}
	if len(content) > agentMaxAttachment {
		return nil, errAgentAttachmentSize
	}

	mimeType := agentContentType(att.Filename, att.ContentType, content)
	info := agentAttachmentInfo{agentAttachment: agentAttachment{
		Filename: att.Filename, ContentType: mimeType, Size: len(content), Inline: att.IsInline,
	}}
	if sameName > 1 {
		info.Note = fmt.Sprintf("The message has %d attachments with this name. Only this one, the first, can be read.", sameName)
	}
	uri := "aerion://attachment/" + url.PathEscape(msg.ID) + "/" + url.PathEscape(att.Filename)
	return agentAttachmentResult(info, uri, content)
}

var errAgentAttachmentSize = fmt.Errorf("the attachment is larger than %d MB; the user can open it in Aerion", agentMaxAttachment>>20)

// findAgentAttachment picks an attachment by name and tells how many share
// that name, because Aerion finds the content in a message by name only.
func findAgentAttachment(attachments []*message.Attachment, filename string) (*message.Attachment, int, error) {
	var found *message.Attachment
	count := 0
	for _, att := range attachments {
		if att.Filename != filename {
			continue
		}
		count++
		if found == nil {
			found = att
		}
	}
	if found == nil {
		return nil, 0, errors.New("the message has no attachment with this filename; see get_message")
	}
	// Agents tend to save files and work with them. Programs stay out.
	if email.IsDangerousFilename(found.Filename) {
		return nil, 0, errors.New("this file type can run programs and is not handed to agents")
	}
	if found.Size > agentMaxAttachment {
		return nil, 0, errAgentAttachmentSize
	}
	return found, count, nil
}

// agentContentType determines what a file really is. Senders often declare
// application/octet-stream, and a wrong image type makes AI models reject it.
func agentContentType(filename, declared string, content []byte) string {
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

// agentAttachmentResult describes the file in a first block and adds its
// content in the form an AI model can use best.
func agentAttachmentResult(info agentAttachmentInfo, uri string, content []byte) (any, error) {
	block := mcp.FileContent(uri, info.ContentType, content)
	switch info.ContentType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		block = mcp.ImageContent(info.ContentType, content)
	default:
		if text, ok := agentAttachmentText(info.ContentType, content); ok {
			block = mcp.TextContent(text)
		}
	}
	header, err := mcp.JSONContent(info)
	if err != nil {
		return nil, err
	}
	return []mcp.Content{header, block}, nil
}

// agentAttachmentText returns the text of a text file. Files too long for the
// agent's context are left to be handed over as a file.
func agentAttachmentText(mimeType string, content []byte) (string, bool) {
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
	return text, text != "" && utf8.RuneCountInString(text) <= agentMaxBody
}
