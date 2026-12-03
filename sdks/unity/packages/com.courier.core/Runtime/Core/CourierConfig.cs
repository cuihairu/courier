// L2 Core: platform-agnostic configuration and scope header constants (contract scope.md Frozen v1).
// Imports no platform API at all; JSON/transport/storage come through injected interfaces (see ITransport/ITokenStore).
namespace Courier.Core
{
    /// <summary>Scope transport headers (scope.md): the URL path and the payload never carry scope fields.</summary>
    public static class ScopeHeaders
    {
        public const string GameId = "X-Courier-Game-Id";
        public const string Env = "X-Courier-Env";
    }

    /// <summary>SDK initialization config: CourierClient.Init({ gameId, env, endpoint }), invisible to callers afterwards.</summary>
    public sealed class CourierConfig
    {
        public const string EnvDev = "dev";
        public const string EnvStaging = "staging";
        public const string EnvProd = "prod";

        public string GameId { get; }
        public string Env { get; }
        public string Endpoint { get; }

        /// <summary>Player locale (RFC 5646, F76): the announcement list automatically carries the language parameter; omitted by default.
        /// The engine-side system language is read in by the integrator; the SDK itself has zero engine API.</summary>
        public string Language { get; }

        public CourierConfig(string gameId, string env, string endpoint, string language = null)
        {
            GameId = gameId;
            Env = env;
            Endpoint = endpoint;
            Language = language;
        }

        /// <summary>Validates the scope contract: game_id is non-empty and env is in the registry (dev/staging/prod, scope.md).</summary>
        public void Validate()
        {
            if (string.IsNullOrWhiteSpace(GameId))
                throw new CourierException(CourierError.InvalidArgument("gameId required"));
            if (!IsValidEnv(Env))
                throw new CourierException(CourierError.InvalidArgument(
                    "env must be one of dev/staging/prod, got: " + (Env ?? "null")));
            if (string.IsNullOrWhiteSpace(Endpoint))
                throw new CourierException(CourierError.InvalidArgument("endpoint required"));
        }

        public static bool IsValidEnv(string env)
        {
            return env == EnvDev || env == EnvStaging || env == EnvProd;
        }
    }
}
