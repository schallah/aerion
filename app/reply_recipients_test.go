package app

import (
	"slices"
	"testing"

	"github.com/hkdb/aerion/internal/account"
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

func addressesOf(addrs []smtp.Address) []string {
	var out []string
	for _, addr := range addrs {
		out = append(out, addr.Address)
	}
	return out
}
