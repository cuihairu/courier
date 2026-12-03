// L2 Core shared types (contract auth.md / primitives.md; wire camelCase, times as RFC3339 ms UTC).
// ../../docs/contract/ is the single source of truth for DTOs; nullable = the contract's optional field is absent.

/** Connection config (a trailing slash on endpoint is tolerated; ApiClient normalizes it). */
export interface CourierConfig {
  readonly endpoint: string;
  readonly gameId: string;
  readonly env: string;
  readonly language?: string; // player locale (RFC 5646, F76): announcement lists automatically carry the language param; omitted when unset
}

/** Account (contract auth.md data model; email is absent for GUEST). */
export interface AccountDto {
  readonly id: string;
  readonly type: string; // EMAIL / GUEST
  readonly email?: string;
  readonly status: string; // ACTIVE / DISABLED / PENDING_DELETE / DELETED(v1.1)
  readonly createdAt: string;
}

/** Session (login/rotation response data). accountId is not on the wire (the gateway never sends it); account-switch detection uses account.id. */
export interface SessionDto {
  readonly account?: AccountDto;
  readonly accessToken: string;
  readonly accessExpiresAt: string;
  readonly refreshToken: string;
  readonly refreshExpiresAt: string;
  readonly deviceId: string;
}

/** GET /v1/identity/session (current session info). */
export interface SessionInfoDto {
  readonly account?: AccountDto;
  readonly sessionId: string;
  readonly deviceId: string;
}

/** Bound devices (a page item of GET /v1/identity/devices; id is the server-side row ID, platform optional). */
export interface DeviceDto {
  readonly id: string;
  readonly deviceId: string;
  readonly platform?: string;
  readonly createdAt: string;
}

export interface DeviceListDto {
  readonly items: readonly DeviceDto[];
  readonly nextCursor?: string;
}

/** POST /v1/identity/account/delete response (v1.1): PENDING_DELETE carries a one-time cancelToken;
 *  DELETED (deleted immediately) carries deletedAt. */
export interface DeleteAccountResult {
  readonly status: string; // PENDING_DELETE / DELETED
  readonly cancelToken?: string;
  readonly pendingDelete?: boolean;
  readonly deletedAt?: string;
}

/** Register/login request (contract auth.md F1/F2). */
export interface CredentialsRequest {
  readonly email: string;
  readonly password: string;
}

/** Guest login request (idempotent per device). */
export interface GuestRequest {
  readonly deviceId: string;
  readonly platform?: string;
}

/** Email binding request (guest promotion; Bearer). */
export interface BindRequest {
  readonly email: string;
  readonly password: string;
}

/** Third-party credential exchange request (contract oauth.md v1.1: the SDK does not bundle a third-party
 *  SDK — integrators wire their own; the credential is sent once, never cached locally; tokenType defaults to ID_TOKEN). */
export interface OAuthExchangeRequest {
  readonly provider: string;
  readonly token: string;
  readonly tokenType?: "ID_TOKEN" | "ACCESS_TOKEN" | "CODE";
  readonly deviceId?: string;
  readonly platform?: string;
}

/** Bound third-party identity (contract oauth.md GET bindings: subject is not returned, preventing client-side leakage). */
export interface OAuthBindingDto {
  readonly provider: string;
  readonly createdAt: string;
}

export interface OAuthBindingListDto {
  readonly items: readonly OAuthBindingDto[];
  readonly nextCursor?: string;
}
