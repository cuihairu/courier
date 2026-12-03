// Real-name domain DTO (contract realname.md Frozen v1 data model; consent group v1.1; camelCase wire aligned).
namespace Courier.Service
{
    /// <summary>Real-name status: state is one of UNVERIFIED/PENDING_REVIEW/VERIFIED/REJECTED;
    /// isMinor/verifiedAt are only issued once VERIFIED (omitted otherwise).</summary>
    public sealed class RealNameStatusDto
    {
        public string State { get; set; }
        public bool? IsMinor { get; set; }
        public string VerifiedAt { get; set; }
    }

    /// <summary>Playable window (F28): nextWindowAt is only issued when not playable.</summary>
    public sealed class RealNameCurfewDto
    {
        public bool Playable { get; set; }
        public string NextWindowAt { get; set; }
    }

    /// <summary>Charge-limit verdict (F29): limit fields null = not issued (adults have no limit).</summary>
    public sealed class RealNameChargeDto
    {
        public bool Allowed { get; set; }
        public int? SingleLimitCents { get; set; }
        public int? MonthlyLimitCents { get; set; }
        public int? MonthlyUsedCents { get; set; }
    }

    /// <summary>Consent status (consent v1.1 six states: UNDECLARED/ADULT/PENDING_PARENT/GRANTED/DENIED/REVOKED;
    /// timestamp fields are only issued in the corresponding state; the verdict is issued by the server, clients must not infer it themselves).</summary>
    public sealed class ConsentStatusDto
    {
        public string State { get; set; }
        public string DeclaredAt { get; set; }
        public string GrantedAt { get; set; }
        public string RevokedAt { get; set; }
        public string RequestExpiresAt { get; set; }
    }

    /// <summary>VPC parent verification request receipt (idempotent while PENDING_PARENT: an unexpired request returns the same requestId).</summary>
    public sealed class ConsentRequestDto
    {
        public string RequestId { get; set; }
        public string RequestExpiresAt { get; set; }
    }
}
