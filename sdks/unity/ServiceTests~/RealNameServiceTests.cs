// Batch 7 acceptance: RealNameService aligned with the realname.md contract wire -
// the submit/status/curfew/charge-check four endpoints, 501 capability-disabled -> null (no error path entered),
// the masking conventions (RealNameMask) and the S2S no-wrapping red line (the compile-time face guarded by packcheck).
// consent group v1.1 (F31): the declare/status/VPC three-endpoint projection, the birth date exists only in the transport chain
// (asserted in the wire body, then discarded), and consent/s2s/* keep the S2S no-wrapping red line.
using System.Linq;
using System.Threading;
using System.Threading.Tasks;
using Courier;
using Courier.Core;
using Courier.Identity;
using Courier.Service;
using Courier.CoreTests;
using Xunit;

namespace Courier.ServiceTests
{
    public class RealNameServiceTests
    {
        static (CourierServices, FakeTransport) NewServices()
        {
            var transport = new FakeTransport();
            var client = new CourierClient(Fixtures.Config(), transport, new FakeTokenStore(),
                new FixedClock(Fixtures.BaseTime));
            transport.EnqueueJson(200, Fixtures.Success(Fixtures.SessionJson()));
            client.InitAsync(CancellationToken.None).Wait();
            client.GuestAsync(new GuestRequest { DeviceId = "device-1", Platform = "ios" },
                CancellationToken.None).Wait();
            return (new CourierServices(client), transport);
        }

        [Fact]
        public async Task Submit_WireAndParse_VerifiedWithMinorFlag()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success(
                "{\"state\":\"VERIFIED\",\"isMinor\":false,\"verifiedAt\":\"2026-10-08T15:00:00.000Z\"}"));

            var status = await svc.RealName.SubmitAsync("张三", "110101199001011234",
                CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal("POST", req.Method);
            Assert.Equal("https://api.example.com/v1/realname/verify", req.Url);
            Assert.Equal("Bearer access-1", req.Headers["Authorization"]);
            Assert.Equal("{\"name\":\"张三\",\"idNumber\":\"110101199001011234\"}", req.JsonBody);
            Assert.Equal("VERIFIED", status.State);
            Assert.False(status.IsMinor.Value);
            Assert.Equal("2026-10-08T15:00:00.000Z", status.VerifiedAt);
        }

        [Fact]
        public async Task Submit_RejectedIsResult_NotException()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success(
                "{\"state\":\"REJECTED\"}"));

            var status = await svc.RealName.SubmitAsync("李四", "110101199001019999",
                CancellationToken.None);

            Assert.Equal("REJECTED", status.State);
            Assert.Null(status.IsMinor); // only VERIFIED carries it
        }

        [Fact]
        public async Task Status_WireAndParse_Unverified()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success("{\"state\":\"UNVERIFIED\"}"));

            var status = await svc.RealName.StatusAsync(CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal("https://api.example.com/v1/realname/status", req.Url);
            Assert.Equal("UNVERIFIED", status.State);
        }

        [Fact]
        public async Task Curfew_WireAndParse_NextWindow()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success(
                "{\"playable\":false,\"nextWindowAt\":\"2026-10-09T20:00:00.000Z\"}"));

            var curfew = await svc.RealName.CurfewAsync(CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal("https://api.example.com/v1/realname/curfew", req.Url);
            Assert.False(curfew.Playable);
            Assert.Equal("2026-10-09T20:00:00.000Z", curfew.NextWindowAt);
        }

        [Fact]
        public async Task ChargeCheck_WireAndParse_Limits()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success(
                "{\"allowed\":false,\"singleLimitCents\":5000,\"monthlyLimitCents\":20000," +
                "\"monthlyUsedCents\":18000}"));

            var charge = await svc.RealName.ChargeCheckAsync(3000, CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal("POST", req.Method);
            Assert.Equal("https://api.example.com/v1/realname/charge-check", req.Url);
            Assert.Equal("{\"amountCents\":3000}", req.JsonBody);
            Assert.False(charge.Allowed);
            Assert.Equal(5000, charge.SingleLimitCents);
            Assert.Equal(20000, charge.MonthlyLimitCents);
            Assert.Equal(18000, charge.MonthlyUsedCents);
        }

        [Fact]
        public async Task CapabilityDisabled_ReturnsNull_NotErrorPath()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(501, Fixtures.Failure("COMMON_CAPABILITY_DISABLED",
                "realname not configured", false));

            var status = await svc.RealName.StatusAsync(CancellationToken.None);

            Assert.Null(status); // contract: the query returns "disabled", the caller hides the UI
        }

        [Fact]
        public async Task CapabilityDisabled_AllEndpointsReturnNull()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(501, Fixtures.Failure("COMMON_CAPABILITY_DISABLED",
                "realname not configured", false));
            transport.EnqueueJson(501, Fixtures.Failure("COMMON_CAPABILITY_DISABLED",
                "realname not configured", false));
            transport.EnqueueJson(501, Fixtures.Failure("COMMON_CAPABILITY_DISABLED",
                "realname not configured", false));

            Assert.Null(await svc.RealName.CurfewAsync(CancellationToken.None));
            Assert.Null(await svc.RealName.ChargeCheckAsync(100, CancellationToken.None));
            Assert.Null(await svc.RealName.SubmitAsync("张三", "110101199001011234",
                CancellationToken.None));
        }

        [Fact]
        public async Task OtherErrors_StillThrow()
        {
            var (svc, transport) = NewServices();
            // RATE_LIMITED retryable=true: the L2 default retry policy is MaxAttempts=3, so all three tiers are enqueued.
            for (var i = 0; i < 3; i++)
            {
                transport.EnqueueJson(429, Fixtures.Failure("RATE_LIMITED", "slow down", true),
                    retryAfter: "1");
            }

            var ex = await Assert.ThrowsAsync<CourierException>(
                () => svc.RealName.SubmitAsync("张三", "110101199001011234",
                    CancellationToken.None));

            Assert.Equal("RATE_LIMITED", ex.Error.WireCode); // only capability-disabled goes to null
            Assert.Equal(4, transport.Requests.Count); // 1 session build + 3 verification calls (retries exhausted)
        }
    }

    // consent group (contract v1.1, F31): testing only the client-side projection (the nested RealName.Consent three methods),
    // gateway-side state-machine/idempotency details are not replicated here.
    public class RealNameConsentTests
    {
        static (CourierServices, FakeTransport) NewServices()
        {
            var transport = new FakeTransport();
            var client = new CourierClient(Fixtures.Config(), transport, new FakeTokenStore(),
                new FixedClock(Fixtures.BaseTime));
            transport.EnqueueJson(200, Fixtures.Success(Fixtures.SessionJson()));
            client.InitAsync(CancellationToken.None).Wait();
            client.GuestAsync(new GuestRequest { DeviceId = "device-1", Platform = "ios" },
                CancellationToken.None).Wait();
            return (new CourierServices(client), transport);
        }

        [Fact]
        public async Task ConsentStatus_WireAndParse_FieldsOnlyInState()
        {
            var (svc, transport) = NewServices();
            // GRANTED state: declaredAt/grantedAt are emitted, revokedAt/requestExpiresAt are absent.
            transport.EnqueueJson(200, Fixtures.Success(
                "{\"state\":\"GRANTED\"," +
                "\"declaredAt\":\"2026-10-17T10:00:00.000Z\"," +
                "\"grantedAt\":\"2026-10-18T09:00:00.000Z\"}"));

            var status = await svc.RealName.Consent.StatusAsync(CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal("GET", req.Method);
            Assert.Equal("https://api.example.com/v1/realname/consent/status", req.Url);
            Assert.Equal("Bearer access-1", req.Headers["Authorization"]);
            Assert.Equal("GRANTED", status.State);
            Assert.Equal("2026-10-17T10:00:00.000Z", status.DeclaredAt);
            Assert.Equal("2026-10-18T09:00:00.000Z", status.GrantedAt);
            Assert.Null(status.RevokedAt);      // only emitted in the REVOKED state
            Assert.Null(status.RequestExpiresAt); // only emitted in the PENDING_PARENT state
        }

        [Fact]
        public async Task DeclareAge_WireBirthDateInBody_RespondsWithVerdict()
        {
            var (svc, transport) = NewServices();
            // declaring the age is the verdict: the response data = the consent status (the six states emitted verbatim, the SDK infers nothing).
            transport.EnqueueJson(200, Fixtures.Success(
                "{\"state\":\"PENDING_PARENT\"," +
                "\"declaredAt\":\"2026-10-17T10:00:00.000Z\"," +
                "\"requestExpiresAt\":\"2026-10-17T22:00:00.000Z\"}"));

            var status = await svc.RealName.Consent.DeclareAgeAsync("2015-06-20",
                CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal("POST", req.Method);
            Assert.Equal("https://api.example.com/v1/realname/consent/declare-age", req.Url);
            // red line: the birth date enters only this one request body, the SDK does not cache it (no later reference to assert).
            Assert.Equal("{\"birthDate\":\"2015-06-20\"}", req.JsonBody);
            Assert.Equal("PENDING_PARENT", status.State);
            Assert.Equal("2026-10-17T10:00:00.000Z", status.DeclaredAt);
            Assert.Equal("2026-10-17T22:00:00.000Z", status.RequestExpiresAt);
        }

        [Fact]
        public async Task RequestParentConsent_EmptyBody_ReturnsRequestId()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success(
                "{\"requestId\":\"req_1\",\"requestExpiresAt\":\"2026-10-17T22:00:00.000Z\"}"));

            var request = await svc.RealName.Consent.RequestParentConsentAsync(
                CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal("POST", req.Method);
            Assert.Equal(
                "https://api.example.com/v1/realname/consent/parent-consent/request", req.Url);
            Assert.Equal("{}", req.JsonBody); // contract-fixed empty body
            Assert.Equal("req_1", request.RequestId);
            Assert.Equal("2026-10-17T22:00:00.000Z", request.RequestExpiresAt);
        }

        [Fact]
        public async Task ConsentCapabilityDisabled_AllEndpointsReturnNull()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(501, Fixtures.Failure("COMMON_CAPABILITY_DISABLED",
                "consent not configured", false));
            transport.EnqueueJson(501, Fixtures.Failure("COMMON_CAPABILITY_DISABLED",
                "consent not configured", false));
            transport.EnqueueJson(501, Fixtures.Failure("COMMON_CAPABILITY_DISABLED",
                "consent not configured", false));

            Assert.Null(await svc.RealName.Consent.StatusAsync(CancellationToken.None));
            Assert.Null(await svc.RealName.Consent.DeclareAgeAsync("2015-06-20",
                CancellationToken.None));
            Assert.Null(await svc.RealName.Consent.RequestParentConsentAsync(
                CancellationToken.None)); // contract: the query returns "disabled", the caller hides the age-gate UI
        }

        [Fact]
        public async Task ConsentOtherErrors_StillThrow()
        {
            var (svc, transport) = NewServices();
            // COMMON_INVALID_ARGUMENT is not retryable, thrown on the single response (no 501 degradation).
            transport.EnqueueJson(400, Fixtures.Failure("COMMON_INVALID_ARGUMENT",
                "bad birthDate", false));

            var ex = await Assert.ThrowsAsync<CourierException>(
                () => svc.RealName.Consent.DeclareAgeAsync("bad", CancellationToken.None));

            Assert.Equal("COMMON_INVALID_ARGUMENT", ex.Error.WireCode); // only capability-disabled goes to null
        }
    }

    public class RealNameMaskTests
    {
        [Theory]
        [InlineData("张三", "张*")]
        [InlineData("李四喜", "李**")]
        [InlineData("O", "O")]
        [InlineData("", "")]
        [InlineData(null, "")]
        public void MaskName_KeepsSurnameOnly(string name, string want)
        {
            Assert.Equal(want, RealNameMask.MaskName(name));
        }

        [Theory]
        [InlineData("110101199001011234", "110***********1234")]
        [InlineData("11010120150620123X", "110***********123X")]
        [InlineData("12345678", "123*5678")]
        [InlineData("1234567", "*******")] // fewer than 8 digits: mask everything, never echo the raw segment
        [InlineData("", "")]
        [InlineData(null, "")]
        public void MaskIdNumber_First3Last4(string id, string want)
        {
            Assert.Equal(want, RealNameMask.MaskIdNumber(id));
        }
    }
}
