// Package mail implements the coreapi.Mail interface as a wrapper over
// Aerion's existing core mail packages (internal/message, internal/folder).
// It covers what the local stores can answer. Everything that needs the mail
// server or the app's action pipeline is added in app/coreimpl_mail.go.
//
// This is the API the Mail extension presents to OTHER extensions. Mail
// itself doesn't consume this package — it uses the underlying stores
// directly.
package mail
