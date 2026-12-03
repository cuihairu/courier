// M5 payment domain DTO (contract payment.md Frozen v1). State machine CREATED→PAID→DELIVERED
// / CREATED|PAID→CLOSED; amounts render as-is (amountCents/currency), the client does no amount math.
using System.Collections.Generic;

namespace Courier.Service
{
    /// <summary>Purchasable SKU (projection of the server price table; amount is the server's pricing fact, rendered as-is).</summary>
    public sealed class PaymentSkuDto
    {
        public string Id { get; set; }
        public string ProductId { get; set; }
        public string Form { get; set; }
        public long AmountCents { get; set; }
        public string Currency { get; set; }
    }

    public sealed class PaymentSkusPageDto
    {
        public List<PaymentSkuDto> Items { get; set; }
        public string NextCursor { get; set; }
    }

    /// <summary>Order snapshot. PayToken appears only once, in the create-order response (consumption belongs to the channel SDK, this SDK does not interpret it);
    /// not returned by detail/list. Delivery awareness = poll this object's Status until DELIVERED.</summary>
    public sealed class PaymentOrderDto
    {
        public string Id { get; set; }
        public string Status { get; set; }
        public string SkuId { get; set; }
        public string ProductId { get; set; }
        public string Form { get; set; }
        public long AmountCents { get; set; }
        public string Currency { get; set; }
        public string PayToken { get; set; }
        public string CreatedAt { get; set; }
        public string UpdatedAt { get; set; }
        public string PaidAt { get; set; }
        public string DeliveredAt { get; set; }
    }

    public sealed class PaymentOrdersPageDto
    {
        public List<PaymentOrderDto> Items { get; set; }
        public string NextCursor { get; set; }
    }
}
