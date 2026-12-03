// M5 payment client (contract payment.md Frozen v1.1). All four player-side endpoints use Bearer;
// POST /v1/payments/callback is the S2S channel callback (the HMAC signature is the auth), not wrapped by the client SDK.
// Order creation accepts only skuId (server-side pricing red line: the client never sends or computes amounts).
// v1.1 delivery awareness: the push is a hint (the payment.paid/delivered payload carries only orderId) + polling is authoritative.
using System.Threading;
using System.Threading.Tasks;
using Courier.Core;

namespace Courier.Service
{
    public sealed class PaymentService
    {
        const string Prefix = "/v1/payments";
        const string CodeCapabilityDisabled = "COMMON_CAPABILITY_DISABLED";

        readonly ApiClient _api;

        public PaymentService(ApiClient api)
        {
            _api = api;
        }

        /// <summary>Purchasable SKU list (projection of the price table; amounts shown as-is).</summary>
        public async Task<PaymentSkusPageDto> GetSkusAsync(CancellationToken ct)
        {
            return await SendOrDisabled<PaymentSkusPageDto>("GET", Prefix + "/skus", null, ct)
                .ConfigureAwait(false);
        }

        /// <summary>Create order: the server prices by skuId → CREATED + PayToken (appears only in this response;
        /// sandbox channels return the simulated payment completion directly, real channels consume it per the channel SDK semantics).</summary>
        public async Task<PaymentOrderDto> CreateOrderAsync(string skuId, CancellationToken ct)
        {
            return await SendOrDisabled<PaymentOrderDto>("POST", Prefix + "/orders",
                new CreateOrderRequest { SkuId = skuId }, ct).ConfigureAwait(false);
        }

        /// <summary>My orders (updatedAt descending; no PayToken).</summary>
        public async Task<PaymentOrdersPageDto> ListOrdersAsync(CancellationToken ct)
        {
            return await SendOrDisabled<PaymentOrdersPageDto>("GET", Prefix + "/orders", null, ct)
                .ConfigureAwait(false);
        }

        /// <summary>Order detail (delivery awareness = poll this endpoint and watch Status; push events are only a "time to refetch" hint;
        /// not owned by the current player → 404, no existence leak).</summary>
        public async Task<PaymentOrderDto> GetOrderAsync(string orderId, CancellationToken ct)
        {
            return await SendOrDisabled<PaymentOrderDto>("GET", Prefix + "/orders/" + orderId, null, ct)
                .ConfigureAwait(false);
        }

        // Degradation semantics: 501 capability off → null (hide store/top-up UI, do not enter the error path); other errors throw as usual.
        async Task<T> SendOrDisabled<T>(string method, string path, object body,
            CancellationToken ct) where T : class
        {
            try
            {
                var json = await _api.SendAsync(method, path, body, true, ct)
                    .ConfigureAwait(false);
                return Json.Deserialize<T>(json);
            }
            catch (CourierException ex)
            {
                if (ex.Error.WireCode == CodeCapabilityDisabled)
                {
                    return null;
                }
                throw;
            }
        }

        sealed class CreateOrderRequest
        {
            public string SkuId { get; set; }
        }
    }
}
