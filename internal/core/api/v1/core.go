package v1

// Core is the aggregate API handle passed to extensions at initialization.
// Extensions hold a reference to Core and access each surface as needed:
//
//	core.Mail().ListMessages(filter)
//	core.Auth().HTTPClient(accountID, scopes)
//	core.UI().RegisterRailTab(req)
//
// Extensions for which a capability is not granted will receive an
// ErrCapabilityDenied from the relevant method. For first-party extensions
// in Phase 1, all capabilities are implicitly granted.
type Core interface {
	Mail() Mail
	Drafts() Drafts
	Composer() Composer
	Contacts() Contacts
	Auth() Auth
	Notifications() Notifications
	UI() UI
	Storage() Storage
	Events() EventBus
	Log() Logger
	HTML() HTML

	// Extension returns what another extension publishes (see Publisher), or
	// (nil, false) if it is not enabled or publishes nothing.
	Extension(id string) (any, bool)
}
