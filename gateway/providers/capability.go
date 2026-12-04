package providers

// Capability is a capability domain = the route prefix /v1/{capability}/ and a key of the config routing table.
//
// The full set matches the mount points in cmd/gateway; a new capability first registers its domain
// prefix in docs/contract/errors.md, then enters here and the routing table. Business names
// (accounts, the backend entity behind announcements, and the like) must not become capability domains.
type Capability string

const (
	CapIdentity      Capability = "identity"      // /v1/identity/*      account and session, M1
	CapAnnouncements Capability = "announcements" // /v1/announcements/* announcements, M2
	CapSupport       Capability = "support"       // /v1/support/*       customer support, M2
	CapMessages      Capability = "messages"      // /v1/messages/*      push channel, M2 (no dedicated error-code prefix; reuses the common codes)
	CapRealname      Capability = "realname"      // /v1/realname/*      realname verification, second half of M2
	CapApp           Capability = "app"           // /v1/app/*           config / branding / version, M3
	CapPlayer        Capability = "player"        // /v1/player/*        player profile, M3
	CapAssistant     Capability = "assistant"     // /v1/assistant/*     assistant, M4
	CapPayments      Capability = "payments"      // /v1/payments/*      payments, M5
	CapMail          Capability = "mail"          // /v1/mail/*          mail, F62
	CapCdk           Capability = "cdk"           // /v1/cdk/*           redeem codes, F62
)

// AllCapabilities is the full mount set: the gateway assembles a route for every known capability
// domain (unconfigured ones answer with the degrade signal).
func AllCapabilities() []Capability {
	return []Capability{
		CapIdentity,
		CapAnnouncements,
		CapSupport,
		CapMessages,
		CapRealname,
		CapApp,
		CapPlayer,
		CapAssistant,
		CapPayments,
		CapMail,
		CapCdk,
	}
}
