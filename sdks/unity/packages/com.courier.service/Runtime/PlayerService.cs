// M3 player profile client (contract player.md Frozen v1). All four endpoints use Bearer;
// 501 capability not wired → null (the caller hides the profile UI, the capability quietly does not exist).
// Red line per the contract: the SDK collects no email/phone/device/behavior fields; character data belongs to each game.
using System.Threading;
using System.Threading.Tasks;
using Courier.Core;

namespace Courier.Service
{
    /// <summary>Profile update request (PATCH): null fields are not sent (only the provided fields change).</summary>
    public sealed class PlayerProfileUpdateRequest
    {
        public string DisplayName { get; set; }
        public string AvatarUrl { get; set; }
    }

    public sealed class PlayerService
    {
        const string Prefix = "/v1/player";
        const string CodeCapabilityDisabled = "COMMON_CAPABILITY_DISABLED";

        readonly ApiClient _api;

        public PlayerService(ApiClient api)
        {
            _api = api;
        }

        /// <summary>Fetch the account profile (lazily created: the first call returns the default profile, display name Player).</summary>
        public async Task<PlayerProfileDto> GetProfileAsync(CancellationToken ct)
        {
            return await SendOrDisabled<PlayerProfileDto>("GET", Prefix + "/profile", null, ct)
                .ConfigureAwait(false);
        }

        /// <summary>Update the profile: passing null for displayName/avatarUrl means leave that field unchanged;
        /// the response body is authoritative (server-trimmed values), callers refresh the UI from the return value.</summary>
        public async Task<PlayerProfileDto> UpdateProfileAsync(string displayName, string avatarUrl,
            CancellationToken ct)
        {
            return await SendOrDisabled<PlayerProfileDto>("PATCH", Prefix + "/profile",
                new PlayerProfileUpdateRequest { DisplayName = displayName, AvatarUrl = avatarUrl },
                ct).ConfigureAwait(false);
        }

        /// <summary>Character mappings bound for this game (boundAt ascending; isolated by scope, server-side semantics).</summary>
        public async Task<PlayerCharactersPageDto> ListCharactersAsync(CancellationToken ct)
        {
            return await SendOrDisabled<PlayerCharactersPageDto>("GET", Prefix + "/characters",
                null, ct).ConfigureAwait(false);
        }

        /// <summary>Bind a character: idempotent (rebinding returns the existing record); cap 50 per account per game.</summary>
        public async Task<PlayerCharacterDto> BindCharacterAsync(string playerId,
            CancellationToken ct)
        {
            return await SendOrDisabled<PlayerCharacterDto>("POST", Prefix + "/characters",
                new BindCharacterRequest { PlayerId = playerId }, ct).ConfigureAwait(false);
        }

        // Degradation semantics: 501 capability off → null (not-enabled state, do not enter the error path); other errors throw as usual.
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

        sealed class BindCharacterRequest
        {
            public string PlayerId { get; set; }
        }
    }
}
