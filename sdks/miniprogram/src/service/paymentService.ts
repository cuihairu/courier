// M5 payment client (contract payment.md Frozen v1.1). All four player-side endpoints are Bearer-authenticated;
// POST /v1/payments/callback is the S2S channel callback (the HMAC signature is the authentication) and is not wrapped by the client SDK.
// Order placement accepts only skuId (server-side pricing red line: the client neither sends nor computes amounts).
// v1.1 fulfillment awareness: pushes are hints (payment.paid/delivered payloads carry only orderId) + polling is authoritative.
import type { ApiClient } from "../core/apiClient.ts";
import type { Page } from "../contract/envelope.ts";
import { isCapabilityDisabled } from "../core/courierError.ts";

const prefix = "/v1/payments";

/** Purchasable SKU (a projection of the server price table; amounts are displayed as-is, the client performs no amount arithmetic). */
export interface PaymentSkuDto {
  readonly id: string;
  readonly productId: string;
  readonly form: string;
  readonly amountCents: number;
  readonly currency: string;
}

/** Order snapshot. payToken appears exactly once, in the order-placement response (consuming it belongs to the channel SDK; this SDK does not interpret it);
 *  detail/list responses never carry it. Fulfillment awareness = polling status until DELIVERED. */
export interface PaymentOrderDto {
  readonly id: string;
  readonly status: string; // CREATED / PAID / DELIVERED / CLOSED
  readonly skuId: string;
  readonly productId: string;
  readonly form: string;
  readonly amountCents: number;
  readonly currency: string;
  readonly payToken?: string;
  readonly createdAt: string;
  readonly updatedAt: string;
  readonly paidAt?: string;
  readonly deliveredAt?: string;
}

export class PaymentService {
  private readonly api: ApiClient;

  constructor(api: ApiClient) {
    this.api = api;
  }

  /** Purchasable SKU list (price table projection; amounts displayed as-is). */
  async getSkusAsync(): Promise<Page<PaymentSkuDto> | null> {
    return await this.sendOrDisabled<Page<PaymentSkuDto>>("GET", prefix + "/skus");
  }

  /** Place an order: the server prices by skuId → CREATED + payToken (present only in this response). */
  async createOrderAsync(skuId: string): Promise<PaymentOrderDto | null> {
    return await this.sendOrDisabled<PaymentOrderDto>("POST", prefix + "/orders", { skuId });
  }

  /** My orders (updatedAt descending; no payToken included). */
  async listOrdersAsync(): Promise<Page<PaymentOrderDto> | null> {
    return await this.sendOrDisabled<Page<PaymentOrderDto>>("GET", prefix + "/orders");
  }

  /** Order detail (fulfillment awareness = polling status; not owned by the current player → 404 without leaking existence). */
  async getOrderAsync(orderId: string): Promise<PaymentOrderDto | null> {
    return await this.sendOrDisabled<PaymentOrderDto>("GET",
      prefix + "/orders/" + encodeURIComponent(orderId));
  }

  // Degradation semantics: 501 capability off → null (hide store/top-up UI, not an error path); other errors are thrown as usual.
  private async sendOrDisabled<T>(method: string, path: string, body?: unknown):
    Promise<T | null> {
    try {
      return await this.api.request<T>(method, path, body, true);
    } catch (e) {
      if (isCapabilityDisabled(e)) {
        return null;
      }
      throw e;
    }
  }
}
