// M3 Player domain-service tests: four-endpoint wire/parsing, Bearer headers, PATCH sending only changed fields,
// idempotent bind-response parsing, 501 -> null, and 400 parameter errors thrown through as typed.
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
    public class PlayerServiceTests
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
        public async Task Profile_Get_WireAndParse_LazyDefault()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success(
                "{\"displayName\":\"Player\",\"createdAt\":\"2026-10-09T12:00:00.000Z\"," +
                "\"updatedAt\":\"2026-10-09T12:00:00.000Z\"}"));

            var p = await svc.Player.GetProfileAsync(CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal("GET", req.Method);
            Assert.Equal("https://api.example.com/v1/player/profile", req.Url);
            Assert.Equal("Bearer access-1", req.Headers["Authorization"]); // contract: the whole domain is Bearer
            Assert.Equal("Player", p.DisplayName);
            Assert.Null(p.AvatarUrl); // absent optional field = null
            Assert.Equal("2026-10-09T12:00:00.000Z", p.CreatedAt);
        }

        [Fact]
        public async Task Profile_Update_SendsOnlyProvidedFields_ResponseAuthoritative()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success(
                "{\"displayName\":\"新名字\",\"avatarUrl\":\"https://cdn.example/a.png\"," +
                "\"createdAt\":\"2026-10-09T12:00:00.000Z\"," +
                "\"updatedAt\":\"2026-10-09T12:01:00.000Z\"}"));

            var p = await svc.Player.UpdateProfileAsync("  新名字  ", null, CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal("PATCH", req.Method);
            // null fields are not sent: only the provided fields are changed (contract "profile update")
            Assert.Equal("{\"displayName\":\"  新名字  \"}", req.JsonBody);
            // the response body is authoritative: the display name is the server-trimmed value, not the raw request value
            Assert.Equal("新名字", p.DisplayName);
            Assert.Equal("https://cdn.example/a.png", p.AvatarUrl);
            Assert.Equal("2026-10-09T12:01:00.000Z", p.UpdatedAt);
        }

        [Fact]
        public async Task Characters_BindAndList_WireAndParse()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success(
                "{\"playerId\":\"char_001\",\"boundAt\":\"2026-10-09T12:02:00.000Z\"}"));

            var bound = await svc.Player.BindCharacterAsync("char_001", CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal("POST", req.Method);
            Assert.Equal("https://api.example.com/v1/player/characters", req.Url);
            Assert.Equal("{\"playerId\":\"char_001\"}", req.JsonBody);
            Assert.Equal("char_001", bound.PlayerId);
            Assert.Equal("2026-10-09T12:02:00.000Z", bound.BoundAt);

            transport.EnqueueJson(200, Fixtures.Success(
                "{\"items\":[{\"playerId\":\"char_001\",\"boundAt\":\"2026-10-09T12:02:00.000Z\"}," +
                "{\"playerId\":\"char_002\",\"boundAt\":\"2026-10-09T12:03:00.000Z\"}]," +
                "\"nextCursor\":\"\"}"));
            var page = await svc.Player.ListCharactersAsync(CancellationToken.None);

            Assert.Equal("https://api.example.com/v1/player/characters",
                transport.Requests.Last().Url);
            Assert.Equal(2, page.Items.Count);        // boundAt ascending (server-guaranteed)
            Assert.Equal("char_002", page.Items[1].PlayerId);
            Assert.Equal("", page.NextCursor);        // v1 single page, cursor always empty
        }

        [Fact]
        public async Task Disabled_AllEndpointsNull()
        {
            var (svc, transport) = NewServices();
            for (int i = 0; i < 4; i++)
            {
                transport.EnqueueJson(501, Fixtures.Failure(
                    "COMMON_CAPABILITY_DISABLED", "capability 'player' not configured", false));
            }

            // Contract: capability not wired -> null, the caller hides the profile UI, no error path entered
            Assert.Null(await svc.Player.GetProfileAsync(CancellationToken.None));
            Assert.Null(await svc.Player.UpdateProfileAsync("名", null, CancellationToken.None));
            Assert.Null(await svc.Player.ListCharactersAsync(CancellationToken.None));
            Assert.Null(await svc.Player.BindCharacterAsync("c1", CancellationToken.None));
        }

        [Fact]
        public async Task Validation400_TypedErrorThrown_NoRetry()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(400, Fixtures.Failure(
                "COMMON_INVALID_ARGUMENT", "displayName 须为 1-30 字符(修剪首尾后)", false));

            // Parameter errors still throw to the caller (empty/overlong after trim is an input error visible to the integrator)
            var ex = await Assert.ThrowsAsync<CourierException>(
                () => svc.Player.UpdateProfileAsync("   ", null, CancellationToken.None));
            Assert.Equal("COMMON_INVALID_ARGUMENT", ex.Error.WireCode);
            Assert.Single(transport.Requests.Skip(1)); // retryable=false, no retry
        }
    }
}
