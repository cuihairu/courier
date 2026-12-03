// Package session is the gateway side of sessions: the gateway's coordination point for token rotation and revocation (M1, batch 3).
//
// Responsibility: session state resolution and revocation signalling; the data facts stay on the AccountProvider implementation side, the gateway stores no business data.
// Implemented here once the contract in docs/contract/auth.md is frozen; batch 2 only created the directory.
package session
