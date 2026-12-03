// Package aggregation emits contract-shaped response envelopes (source: docs/contract/primitives.md, errors.md).
//
// Success {"data":...}; failure {"error":{code,message,retryable},"traceId":...}; the two are mutually exclusive.
// The code → HTTP/retryable mapping is transcribed from the frozen table in docs/contract/errors.md v1;
// domain business codes are registered in codeTable as each domain contract freezes.
package aggregation

import (
	"encoding/json"
	"net/http"
)

// Contract-frozen error codes (source: docs/contract/errors.md error table v1).
const (
	CodeInternal           = "COMMON_INTERNAL"
	CodeInvalidArgument    = "COMMON_INVALID_ARGUMENT"
	CodeUnauthenticated    = "COMMON_UNAUTHENTICATED"
	CodePermissionDenied   = "COMMON_PERMISSION_DENIED"
	CodeNotFound           = "COMMON_NOT_FOUND"
	CodeCapabilityDisabled = "COMMON_CAPABILITY_DISABLED"
	CodeUnavailable        = "COMMON_UNAVAILABLE"
	CodeRateLimited        = "RATE_LIMITED"
	CodeScopeMismatch      = "SCOPE_MISMATCH"

	CodeInvalidCredentials = "AUTH_INVALID_CREDENTIALS"
	CodeTokenExpired       = "AUTH_TOKEN_EXPIRED"
	CodeTokenRevoked       = "AUTH_TOKEN_REVOKED"
	CodeRefreshReused      = "AUTH_REFRESH_REUSED"
	CodeAccountDisabled    = "AUTH_ACCOUNT_DISABLED"
	CodeDeviceLimit        = "AUTH_DEVICE_LIMIT"
	CodeEmailTaken         = "AUTH_EMAIL_TAKEN"
	CodeAccountPending     = "AUTH_ACCOUNT_PENDING_DELETE" // v5,auth.md v1.1
	CodeDeleteTokenInvalid = "AUTH_DELETE_TOKEN_INVALID"   // v5,auth.md v1.1
	CodeSessionConflict    = "SESSION_CONFLICT"

	CodeAnnouncementNotFound  = "ANNOUNCEMENT_NOT_FOUND"
	CodeSupportTicketNotFound = "SUPPORT_TICKET_NOT_FOUND"
	CodeSupportTicketClosed   = "SUPPORT_TICKET_CLOSED"

	CodeOauthProviderUnknown = "OAUTH_PROVIDER_UNKNOWN" // v6,oauth.md v1
	CodeOauthIdentityInvalid = "OAUTH_IDENTITY_INVALID" // v6,oauth.md v1
	CodeOauthIdentityTaken   = "OAUTH_IDENTITY_TAKEN"

	CodeSupportAttachmentTooLarge = "SUPPORT_ATTACHMENT_TOO_LARGE" // v7,support.md attachment
	CodeSupportAttachmentLimit    = "SUPPORT_ATTACHMENT_LIMIT"     // v7,support.md attachment

	CodeSupportPenaltyNotFound = "SUPPORT_PENALTY_NOT_FOUND" // v8,support.md F45
	CodeSupportAppealExists    = "SUPPORT_APPEAL_EXISTS"     // v8,support.md F45

	CodeRealNameRequired = "REALNAME_REQUIRED"
	CodeRealNameRejected = "REALNAME_REJECTED"
	CodeRealNamePending  = "REALNAME_PENDING_REVIEW"
	CodeRealNameCurfew   = "REALNAME_CURFEW_BLOCKED"
	CodeRealNameCharge   = "REALNAME_CHARGE_BLOCKED"

	CodeConfigNotFound     = "CONFIG_NOT_FOUND"
	CodeMaintenance        = "APP_MAINTENANCE"
	CodeVersionUnsupported = "APP_VERSION_UNSUPPORTED"

	CodePaymentSkuNotFound   = "PAYMENT_SKU_NOT_FOUND"
	CodePaymentOrderNotFound = "PAYMENT_ORDER_NOT_FOUND"
	CodePaymentRiskRejected  = "PAYMENT_RISK_REJECTED"
	CodePaymentInvalidSign   = "PAYMENT_INVALID_SIGNATURE"
	CodePaymentOrderState    = "PAYMENT_ORDER_STATE"

	CodeMailNotFound = "MAIL_NOT_FOUND" // v9,mail.md
	CodeCdkNotFound  = "CDK_NOT_FOUND"  // v9,cdk.md
	CodeCdkExhausted = "CDK_EXHAUSTED"  // v9,cdk.md
)

// codeSpec is the frozen mapping: code → HTTP status + retryable.
type codeSpec struct {
	status    int
	retryable bool
}

// codeTable is transcribed from the docs/contract/errors.md error table v1; the semantics of the codes are frozen.
var codeTable = map[string]codeSpec{
	CodeInternal:           {http.StatusInternalServerError, true},
	CodeInvalidArgument:    {http.StatusBadRequest, false},
	CodeUnauthenticated:    {http.StatusUnauthorized, false},
	CodePermissionDenied:   {http.StatusForbidden, false},
	CodeNotFound:           {http.StatusNotFound, false},
	CodeCapabilityDisabled: {http.StatusNotImplemented, false},
	CodeUnavailable:        {http.StatusServiceUnavailable, true},
	CodeRateLimited:        {http.StatusTooManyRequests, true},
	CodeScopeMismatch:      {http.StatusBadRequest, false},

	CodeInvalidCredentials: {http.StatusUnauthorized, false},
	CodeTokenExpired:       {http.StatusUnauthorized, false},
	CodeTokenRevoked:       {http.StatusUnauthorized, false},
	CodeRefreshReused:      {http.StatusUnauthorized, false},
	CodeAccountDisabled:    {http.StatusForbidden, false},
	CodeDeviceLimit:        {http.StatusForbidden, false},
	CodeEmailTaken:         {http.StatusConflict, false},
	CodeAccountPending:     {http.StatusForbidden, false},
	CodeDeleteTokenInvalid: {http.StatusUnauthorized, false},
	CodeSessionConflict:    {http.StatusConflict, false},

	CodeAnnouncementNotFound:  {http.StatusNotFound, false},
	CodeSupportTicketNotFound: {http.StatusNotFound, false},
	CodeSupportTicketClosed:   {http.StatusConflict, false},

	CodeOauthProviderUnknown: {http.StatusBadRequest, false},
	CodeOauthIdentityInvalid: {http.StatusUnauthorized, false},
	CodeOauthIdentityTaken:   {http.StatusConflict, false},

	CodeSupportAttachmentTooLarge: {http.StatusRequestEntityTooLarge, false},
	CodeSupportAttachmentLimit:    {http.StatusConflict, false},

	CodeSupportPenaltyNotFound: {http.StatusNotFound, false},
	CodeSupportAppealExists:    {http.StatusConflict, false},

	CodeRealNameRequired: {http.StatusForbidden, false},
	CodeRealNameRejected: {http.StatusForbidden, false},
	CodeRealNamePending:  {http.StatusForbidden, false},
	CodeRealNameCurfew:   {http.StatusForbidden, false},
	CodeRealNameCharge:   {http.StatusForbidden, false},

	CodeConfigNotFound:     {http.StatusNotFound, false},
	CodeMaintenance:        {http.StatusServiceUnavailable, false},
	CodeVersionUnsupported: {http.StatusUpgradeRequired, false},

	CodePaymentSkuNotFound:   {http.StatusNotFound, false},
	CodePaymentOrderNotFound: {http.StatusNotFound, false},
	CodePaymentRiskRejected:  {http.StatusForbidden, false},
	CodePaymentInvalidSign:   {http.StatusForbidden, false},
	CodePaymentOrderState:    {http.StatusConflict, false},

	CodeMailNotFound: {http.StatusNotFound, false},
	CodeCdkNotFound:  {http.StatusNotFound, false},
	CodeCdkExhausted: {http.StatusConflict, false},
}

// Error is the contract error body (errors.md "error body").
type Error struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

// failureEnvelope is the failure envelope: only error + traceId, mutually exclusive with data.
type failureEnvelope struct {
	Error   Error  `json:"error"`
	TraceID string `json:"traceId"`
}

// WriteData writes the success envelope: {"data":...} (primitives.md "a success response carries only data").
// When data is nil the output is {"data":null}; any other empty-object semantics are the caller's job (struct{}{} gives {}).
func WriteData(w http.ResponseWriter, data any) {
	writeJSON(w, http.StatusOK, map[string]any{"data": data})
}

// WriteError writes the failure envelope: {"error":{code,message,retryable},"traceId":...};
// the HTTP status and retryable come from the frozen codeTable mapping; unregistered codes default conservatively to 500.
// traceId is mandatory: the contract requires every failure response body to carry a 32-hex traceId.
func WriteError(w http.ResponseWriter, traceID, code, message string) {
	spec, ok := codeTable[code]
	if !ok {
		spec = codeSpec{http.StatusInternalServerError, true}
	}
	writeJSON(w, spec.status, failureEnvelope{
		Error:   Error{Code: code, Message: message, Retryable: spec.retryable},
		TraceID: traceID,
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		// The envelope holds only strings/booleans, so marshal should not fail; fallback: write a bare 500.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"code":"COMMON_INTERNAL","message":"marshal failed","retryable":true},"traceId":""}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// CodeError is a contract error (carrying a frozen error code); callers can inspect its Code before writing the envelope.
type CodeError struct{ Code string }

func (e *CodeError) Error() string { return e.Code }
