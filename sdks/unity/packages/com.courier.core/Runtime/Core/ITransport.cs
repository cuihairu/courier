// L2 Core: transport interface (platform agnostic). L3 Adapter implements it with each platform's network stack
// (Unity: UnityWebRequest; HTTP/JSON per docs/contract/primitives.md).
using System.Collections.Generic;
using System.Threading;
using System.Threading.Tasks;

namespace Courier.Core
{
    /// <summary>A single HTTP request (JSON wire format, contract primitives.md).</summary>
    public sealed class TransportRequest
    {
        public string Method { get; set; }
        public string Url { get; set; }
        public IDictionary<string, string> Headers { get; set; }
        public string JsonBody { get; set; }
        public int TimeoutMs { get; set; }
    }

    /// <summary>A single HTTP response (raw text; envelope parsing stays in Core).</summary>
    public sealed class TransportResponse
    {
        public int StatusCode { get; set; }
        public IDictionary<string, string> Headers { get; set; }
        public string Body { get; set; }
    }

    public interface ITransport
    {
        /// <summary>Sends the request; network-layer failures are normalized by the Adapter into TransportException, and Core retries under COMMON_UNAVAILABLE semantics.</summary>
        Task<TransportResponse> SendAsync(TransportRequest request, CancellationToken cancellationToken);
    }

    /// <summary>Network-layer exception (thrown by the Adapter; Core catches it and handles it as retryable).</summary>
    public class TransportException : System.Exception
    {
        public TransportException(string message, System.Exception inner) : base(message, inner) { }
    }
}
