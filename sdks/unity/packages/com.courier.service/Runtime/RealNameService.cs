// Late-M2 real-name domain client (contract realname.md Frozen v1; consent group v1.1, F31).
// Red line enforced: name/ID number are transmitted once via SubmitAsync only; the SDK never caches, persists, or logs them;
// consent birth date has the same red line (transmitted once via DeclareAgeAsync; UI shows the year only);
// playtime-report and consent/s2s/* are S2S endpoints (F30/v1.1); the SDK does not wrap them - integrator server calls them directly.
using System.Threading;
using System.Threading.Tasks;
using Courier.Core;

namespace Courier.Service
{
    /// <summary>Real-name submit request (POST /v1/realname/verify). Fields live only on the transport path; do not persist.</summary>
    public sealed class RealNameSubmitRequest
    {
        public string Name { get; set; }
        public string IdNumber { get; set; }
    }

    public sealed class RealNameService
    {
        const string Prefix = "/v1/realname";
        const string CodeCapabilityDisabled = "COMMON_CAPABILITY_DISABLED";
        readonly ApiClient _api;

        /// <summary>Nested consent face (contract v1.1 projection RealName.Consent).</summary>
        public ConsentService Consent { get; }

        public RealNameService(ApiClient api)
        {
            _api = api;
            Consent = new ConsentService(api);
        }

        /// <summary>Submit verification (F27). REJECTED/PENDING_REVIEW are valid submit results, not errors.
        /// Capability disabled (501 COMMON_CAPABILITY_DISABLED) → return null; callers hide the real-name UI,
        /// without entering the error path (contract "capability switch" section).</summary>
        public async Task<RealNameStatusDto> SubmitAsync(string name, string idNumber,
            CancellationToken ct)
        {
            return await SendOrDisabled<RealNameStatusDto>("POST", Prefix + "/verify",
                new RealNameSubmitRequest { Name = name, IdNumber = idNumber }, ct)
                .ConfigureAwait(false);
        }

        /// <summary>Status query (F27): UNVERIFIED/PENDING_REVIEW/VERIFIED/REJECTED;
        /// isMinor is only issued by the server once VERIFIED. Capability disabled → null.</summary>
        public async Task<RealNameStatusDto> StatusAsync(CancellationToken ct)
        {
            return await SendOrDisabled<RealNameStatusDto>("GET", Prefix + "/status", null, ct)
                .ConfigureAwait(false);
        }

        /// <summary>Playable window query (F28): when playable=false, nextWindowAt gives the next window.
        /// Capability disabled → null (the integrator decides whether to restrict).</summary>
        public async Task<RealNameCurfewDto> CurfewAsync(CancellationToken ct)
        {
            return await SendOrDisabled<RealNameCurfewDto>("GET", Prefix + "/curfew", null, ct)
                .ConfigureAwait(false);
        }

        /// <summary>Charge-limit check (F29): a pre-check before placing a payment order; limit fields 0 = not issued.
        /// Capability disabled → null (payments are not blocked; up to the integrator).</summary>
        public async Task<RealNameChargeDto> ChargeCheckAsync(int amountCents,
            CancellationToken ct)
        {
            return await SendOrDisabled<RealNameChargeDto>("POST", Prefix + "/charge-check",
                new RealNameChargeRequest { AmountCents = amountCents }, ct)
                .ConfigureAwait(false);
        }

        // Real-name-domain-specific degradation: 501 capability-disabled maps per contract to "not enabled" (null), not the exception path.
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
                    return null; // contract: query endpoints report "not enabled"; integrators hide the UI accordingly
                }
                throw; // other errors (arguments/throttling/network) propagate to caller branches as usual
            }
        }
    }

    public sealed class RealNameChargeRequest
    {
        public int AmountCents { get; set; }
    }

    /// <summary>Age declaration request (POST /v1/realname/consent/declare-age).
    /// Fields live only on the transport path; do not persist (red line: birth date is never cached, persisted, or collected for diagnostics).</summary>
    public sealed class ConsentDeclareRequest
    {
        public string BirthDate { get; set; }
    }

    /// <summary>RealName.Consent age gate / parent consent (contract realname.md v1.1, F31;
    /// mounted at /v1/realname/consent/*, player Bearer authentication).
    /// Off by default: 501 COMMON_CAPABILITY_DISABLED → null, integrators hide the age-gate UI,
    /// without entering the error path (as in real-name domain v1); the verdict travels in the 200 payload, no new error codes.
    /// The OnConsentChanged callback is reserved: it consumes SSE realname.consent.updated (same
    /// frame shape as config.updated); event dispatch lives in the integrator, the SDK ships no built-in subscription;
    /// stopping diagnostics after REVOKED arrives is a diagnostics.md placeholder.</summary>
    public sealed class ConsentService
    {
        const string ConsentPrefix = "/v1/realname/consent";
        const string CodeCapabilityDisabled = "COMMON_CAPABILITY_DISABLED";
        static readonly object EmptyBody = new { }; // contract-mandated empty body {}
        readonly ApiClient _api;

        public ConsentService(ApiClient api)
        {
            _api = api;
        }

        /// <summary>Consent status query (six states; timestamps are only issued in the corresponding state). Capability disabled → null.</summary>
        public async Task<ConsentStatusDto> StatusAsync(CancellationToken ct)
        {
            return await SendOrDisabled<ConsentStatusDto>("GET", ConsentPrefix + "/status",
                null, ct).ConfigureAwait(false);
        }

        /// <summary>Age declaration (declaring is deciding: the response data = consent status; anti-walkback: repeat declarations only tighten).
        /// Red line: birthDate is transmitted once in this call only; the SDK never caches, persists, or collects it for diagnostics,
        /// and the UI shows the year only. Capability disabled → null.</summary>
        public async Task<ConsentStatusDto> DeclareAgeAsync(string birthDate,
            CancellationToken ct)
        {
            return await SendOrDisabled<ConsentStatusDto>("POST",
                ConsentPrefix + "/declare-age",
                new ConsentDeclareRequest { BirthDate = birthDate }, ct).ConfigureAwait(false);
        }

        /// <summary>Issue a VPC parent-consent request (only issuable in the PENDING_PARENT state; idempotent within the request window,
        /// returning the same requestId while unexpired). Capability disabled → null.</summary>
        public async Task<ConsentRequestDto> RequestParentConsentAsync(CancellationToken ct)
        {
            return await SendOrDisabled<ConsentRequestDto>("POST",
                ConsentPrefix + "/parent-consent/request", EmptyBody, ct).ConfigureAwait(false);
        }

        // Consent-domain-specific degradation: 501 capability-disabled maps per contract to "not enabled" (null), not the exception path.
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
                    return null; // contract: query reports "not enabled"; integrators hide the age-gate UI
                }
                throw; // other errors (arguments/throttling/network) propagate to caller branches as usual
            }
        }
    }
}
