// M3 player profile domain DTO (contract player.md Frozen v1). wire camelCase is
// mapped uniformly by the Core Json resolver; createdAt/updatedAt are server timestamp strings, the SDK does not interpret them.
using System.Collections.Generic;

namespace Courier.Service
{
    /// <summary>Account profile: lazily created (default display name Player), displayName 1-30 chars (server-trimmed).</summary>
    public sealed class PlayerProfileDto
    {
        public string DisplayName { get; set; }
        public string AvatarUrl { get; set; }
        public string CreatedAt { get; set; }
        public string UpdatedAt { get; set; }
    }

    /// <summary>Bound character: account↔character mapping (character data belongs to each game, this domain stores only the mapping).</summary>
    public sealed class PlayerCharacterDto
    {
        public string PlayerId { get; set; }
        public string BoundAt { get; set; }
    }

    /// <summary>Paged character mapping: the v1 gateway returns a single page (nextCursor is always empty, the field is kept for forward compatibility).</summary>
    public sealed class PlayerCharactersPageDto
    {
        public List<PlayerCharacterDto> Items { get; set; }
        public string NextCursor { get; set; }
    }
}
