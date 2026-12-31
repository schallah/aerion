package app

import (
	"fmt"
	"strings"

	"github.com/hkdb/aerion/internal/authresults"
	"github.com/hkdb/aerion/internal/folder"
	"github.com/hkdb/aerion/internal/message"
)

// ============================================================================
// Sender authentication (SPF, DKIM, DMARC) - Exposed to frontend via Wails
// ============================================================================

// GetSenderAuthentication returns what the user's mail provider found out
// about the sender domain of a message (#552). It returns nil for sent mail
// and drafts, which no provider checks.
func (a *App) GetSenderAuthentication(messageID string) (*authresults.Verdict, error) {
	msg, err := a.messageStore.Get(messageID)
	if err != nil {
		return nil, fmt.Errorf("failed to get message: %w", err)
	}
	if msg == nil {
		return nil, fmt.Errorf("message not found: %s", messageID)
	}

	f, err := a.folderStore.Get(msg.FolderID)
	if err != nil {
		return nil, fmt.Errorf("failed to get folder: %w", err)
	}
	if msg.IsDraft || (f != nil && (f.Type == folder.TypeSent || f.Type == folder.TypeDrafts)) {
		return nil, nil
	}

	acc, err := a.accountStore.Get(msg.AccountID)
	if err != nil {
		return nil, fmt.Errorf("failed to get account: %w", err)
	}
	serverID, err := a.accountStore.GetTrustedAuthServer(msg.AccountID)
	if err != nil {
		return nil, fmt.Errorf("failed to get trusted authentication server: %w", err)
	}

	headers, err := a.authResultHeaders(msg)
	if err != nil {
		return nil, err
	}

	verdict := authresults.Evaluate(headers, authresults.Trust{ServerID: serverID, IMAPHost: acc.IMAPHost}, msg.FromEmail)
	return &verdict, nil
}

// authResultHeaders returns the Authentication-Results headers of a message.
// Messages synced by an older version do not have them yet; for those they
// are fetched once and stored.
func (a *App) authResultHeaders(msg *message.Message) ([]authresults.Header, error) {
	stored, known, err := a.messageStore.GetAuthResults(msg.ID)
	if err != nil {
		return nil, err
	}
	if !known {
		stored, err = a.syncEngine.FetchAuthResults(a.ctx, msg.AccountID, msg.FolderID, msg.UID)
		if err != nil {
			return nil, fmt.Errorf("failed to fetch authentication results: %w", err)
		}
		if err := a.messageStore.SetAuthResults(msg.ID, stored); err != nil {
			return nil, err
		}
	}

	headers, err := authresults.Decode(stored)
	if err != nil {
		return nil, fmt.Errorf("failed to read authentication results: %w", err)
	}
	return headers, nil
}

// GetTrustedAuthServer returns the server name whose authentication results
// are trusted for an account. Empty means automatic detection.
func (a *App) GetTrustedAuthServer(accountID string) (string, error) {
	return a.accountStore.GetTrustedAuthServer(accountID)
}

// SetTrustedAuthServer sets the server name whose authentication results are
// trusted for an account. An empty name switches back to automatic detection.
func (a *App) SetTrustedAuthServer(accountID, server string) error {
	server = strings.ToLower(strings.TrimSpace(server))
	if server != "" && !authresults.IsServerName(server) {
		return fmt.Errorf("invalid server name: %s", server)
	}
	return a.accountStore.SetTrustedAuthServer(accountID, server)
}
