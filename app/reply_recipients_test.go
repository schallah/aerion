package app

import (
	"errors"
	"slices"
	"testing"

	"github.com/hkdb/aerion/internal/account"
	"github.com/hkdb/aerion/internal/imap"
	"github.com/hkdb/aerion/internal/message"
	"github.com/hkdb/aerion/internal/smtp"
)

// TestReplyRecipients covers who a reply goes to, in the main window as well
// as in the detached composer.
func TestReplyRecipients(t *testing.T) {
	identities := []*account.Identity{{Email: "me@x.test"}, {Email: "alias@x.test"}}
	tests := []struct {
		name   string
		mode   string
		msg    message.Message
		wantTo []string
		wantCc []string
	}{
		{"sender", "reply", message.Message{FromEmail: "bob@y.test", ToList: "me@x.test"}, []string{"bob@y.test"}, nil},
		{"Reply-To wins over the sender", "reply", message.Message{FromEmail: "form@y.test", ReplyTo: "customer@z.test"}, []string{"customer@z.test"}, nil},
		{"Reply-To with reply-all", "reply-all",
			message.Message{FromEmail: "form@y.test", ReplyTo: "customer@z.test", ToList: "me@x.test, ann@y.test", CcList: "Ann@y.test, alias@x.test, carl@y.test"},
			[]string{"customer@z.test", "ann@y.test"}, []string{"carl@y.test"}},
		{"own message", "reply", message.Message{FromEmail: "me@x.test", ToList: "bob@y.test"}, []string{"me@x.test"}, nil},
		{"own message with reply-all", "reply-all", message.Message{FromEmail: "me@x.test", ToList: "bob@y.test"}, []string{"bob@y.test"}, nil},
		{"own message to oneself with reply-all", "reply-all", message.Message{FromEmail: "me@x.test", ToList: "alias@x.test"}, []string{"me@x.test"}, nil},
		{"forward", "forward", message.Message{FromEmail: "bob@y.test", ReplyTo: "customer@z.test"}, nil, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			to, cc := replyRecipients(identities, &tc.msg, tc.mode)
			if got := addressesOf(to); !slices.Equal(got, tc.wantTo) {
				t.Errorf("To = %v, want %v", got, tc.wantTo)
			}
			if got := addressesOf(cc); !slices.Equal(got, tc.wantCc) {
				t.Errorf("Cc = %v, want %v", got, tc.wantCc)
			}
		})
	}
}

// TestPrepareReply_SameInBothWindows checks that both windows answer the
// Reply-To address, and report a forward that may lack attachments.
func TestPrepareReply_SameInBothWindows(t *testing.T) {
	raw := []byte("From: form@y.test\r\nMessage-ID: <m1@x.test>\r\nSubject: Hello\r\nContent-Type: text/html\r\n\r\n<p>Text</p>\r\n")
	a := newForwardApp(t, raw, func(string) (*imap.ClientConfig, error) { return nil, errors.New("offline") })
	if _, err := a.db.Exec(`UPDATE messages SET reply_to = 'customer@z.test', size = ? WHERE id = 'm1'`, 51*1024*1024); err != nil {
		t.Fatal(err)
	}
	prepare := map[string]func(mode string) *smtp.ComposeMessage{
		"main window": func(mode string) *smtp.ComposeMessage {
			msg, err := a.PrepareReply("m1", mode)
			if err != nil {
				t.Fatalf("PrepareReply: %v", err)
			}
			return msg
		},
		"detached": func(mode string) *smtp.ComposeMessage { return prepareDetached(t, a, mode) },
	}
	for name, prepareReply := range prepare {
		t.Run(name, func(t *testing.T) {
			if got := addressesOf(prepareReply("reply").To); !slices.Equal(got, []string{"customer@z.test"}) {
				t.Errorf("To = %v, want the Reply-To address", got)
			}
			if !prepareReply("forward").AttachmentsIncomplete {
				t.Error("a forward of a message over the parse limit is not reported as incomplete")
			}
		})
	}
}

func addressesOf(addrs []smtp.Address) []string {
	var out []string
	for _, addr := range addrs {
		out = append(out, addr.Address)
	}
	return out
}
