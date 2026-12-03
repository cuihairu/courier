// F62 CDK domain DTO (contract cdk.md Frozen v1). Redeem same code again for the same account -> repeated=true.
namespace Courier.Service
{
    /// <summary>Redemption result.</summary>
    public sealed class RedeemResultDto
    {
        public string Code { get; set; }
        public string Grant { get; set; }
        public bool Repeated { get; set; }
    }
}
