// Package auth is gateway authentication: credentials → identity (M1, batch 3).
//
// Responsibility: validate the access token / guest credentials and inject the identity into the request context;
// boundary: registration/login go through AccountProvider (providers/), scope validation lives in scope/ and middleware/,
// implemented here once the contract in docs/contract/auth.md is frozen; batch 2 only created the directory.
package auth
