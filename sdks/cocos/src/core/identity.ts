// L2 Core identity domain (contract auth.md F1–F4 + v1.1 account deletion). register/login/guest are
// anonymous, bind needs Bearer; every success response is a new session (except bind, which returns
// the account) — handed to the owner via onSession for storage. restore/refresh rotation/logout revocation: SessionService.
import type { ApiClient } from "./apiClient.ts";
import type {
  AccountDto,
  BindRequest,
  CredentialsRequest,
  DeleteAccountResult,
  GuestRequest,
  OAuthBindingDto,
  OAuthBindingListDto,
  OAuthExchangeRequest,
  SessionDto,
} from "./types.ts";

const prefix = "/v1/identity/";

export class IdentityService {
  private readonly api: ApiClient;
  private readonly onSession: (session: SessionDto) => void;

  constructor(api: ApiClient, onSession: (session: SessionDto) => void) {
    this.api = api;
    this.onSession = onSession;
  }

  /** Email+password register and login (F1). */
  async register(request: CredentialsRequest): Promise<SessionDto> {
    return await this.send<SessionDto>("POST", "register", request, false);
  }

  /** Email+password login (F2). */
  async login(request: CredentialsRequest): Promise<SessionDto> {
    return await this.send<SessionDto>("POST", "login", request, false);
  }

  /** Guest login (F3, idempotent per device: the same device lands on the same guest account). */
  async guest(request: GuestRequest): Promise<SessionDto> {
    return await this.send<SessionDto>("POST", "guest", request, false);
  }

  /** Binds email to a guest account (promotion, F4; Bearer; returns the promoted account). */
  async bind(request: BindRequest): Promise<AccountDto> {
    return await this.send<AccountDto>("POST", "bind", request, true);
  }

  /** refresh rotation (F5, anonymous; response is the new session after rotation). */
  async refresh(refreshToken: string): Promise<SessionDto> {
    return await this.send<SessionDto>("POST", "refresh", { refreshToken }, false);
  }

  /** Deletes the account (v1.1): acceptance revokes all sessions. EMAIL goes through a grace period
   *  (response PENDING_DELETE + one-time cancelToken), GUEST is deleted at once (response DELETED + deletedAt); login is refused during the grace period. */
  async deleteAccount(): Promise<DeleteAccountResult> {
    return await this.api.request<DeleteAccountResult>(
      "POST", prefix + "account/delete", undefined, true);
  }

  /** Cancels deletion within the grace period (v1.1, anonymous): cancelToken is one-time; already-revoked sessions are not restored, a new login is required. */
  async cancelDelete(cancelToken: string): Promise<void> {
    await this.api.request<unknown>(
      "POST", prefix + "account/delete/cancel", { cancelToken }, false);
  }

  /** Exchanges a third-party credential for a session (v1.1 oauth.md): no match creates a type=OAUTH account, a hit
   *  logs into that same account (a new session is issued each time). OAUTH_IDENTITY_INVALID → guide re-authorization,
   *  never auto retry; OAUTH_PROVIDER_UNKNOWN → this login method is unavailable (possibly unconfigured), hide its entry. */
  async oauthExchange(request: OAuthExchangeRequest): Promise<SessionDto> {
    return await this.send<SessionDto>("POST", "oauth/exchange", request, false);
  }

  /** Binds a third-party identity to the current account (v1.1 oauth.md; Bearer): for one-tap login next time.
   *  OAUTH_IDENTITY_TAKEN → this identity is already bound to another account; guide the user to sign in with that account. */
  async oauthBind(provider: string, token: string): Promise<OAuthBindingDto> {
    return await this.send<OAuthBindingDto>("POST", "oauth/bind", { provider, token }, true);
  }

  /** Unbinds a given provider (v1.1 oauth.md; Bearer, idempotent; unbinding does not affect the account itself). */
  async oauthUnbind(provider: string): Promise<void> {
    await this.api.request<unknown>(
      "DELETE", prefix + "oauth/bindings/" + encodeURIComponent(provider), undefined, true);
  }

  /** List of bindings on the current account (v1.1 oauth.md; Bearer; ascending by createdAt, subject is not returned). */
  async oauthBindings(): Promise<OAuthBindingListDto> {
    return await this.api.request<OAuthBindingListDto>(
      "GET", prefix + "oauth/bindings", undefined, true);
  }

  private async send<T>(method: string, action: string, body: unknown,
    withAuth: boolean): Promise<T> {
    const data = await this.api.request<T>(method, prefix + action, body, withAuth);
    if (data instanceof Object && "accessToken" in (data as object)) {
      this.onSession(data as unknown as SessionDto);
    }
    return data;
  }
}
