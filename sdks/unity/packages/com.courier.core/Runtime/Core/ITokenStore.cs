// L2 Core: token storage interface. L3 Adapter implements it with platform secure storage
// (Unity: encrypted storage, plaintext PlayerPrefs forbidden -- architecture.md "Security Boundary").
namespace Courier.Core
{
    /// <summary>Persisted credentials of the current session (fields aligned with the auth.md Frozen v1 session DTO).</summary>
    public sealed class StoredTokens
    {
        public string AccountId { get; set; }
        public string SessionId { get; set; }
        public string DeviceId { get; set; }
        public string AccessToken { get; set; }
        public string AccessExpiresAt { get; set; }  // RFC3339 ms UTC (contract primitives.md)
        public string RefreshToken { get; set; }
        public string RefreshExpiresAt { get; set; }
    }

    public interface ITokenStore
    {
        /// <summary>Reads the persisted credentials; returns null when there is no session.</summary>
        StoredTokens Load();
        void Save(StoredTokens tokens);
        void Clear();
    }
}
