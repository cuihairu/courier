// L2 Core: messages SSE streaming transport interface surface (pure logic, no platform references).
// Platform wiring (the ISseSource implementation) belongs to L3 Adapter; reconnection orchestration (depending on SseParser) lives in the
// SseStreamClient of Service -- Core defines the seam and does not depend back on Service.
// Semantics per SseStreamClient; contract messages.md client requirements: 501 -> degrade to pure polling,
// 401 -> terminal, exponential backoff reconnect on disconnect, Retry-After takes precedence, clean stop via CancellationToken.
using System;
using System.Collections.Generic;
using System.Threading;
using System.Threading.Tasks;

namespace Courier.Core
{
    /// <summary>The request for one stream connection attempt (base headers exclude Authorization; the client fetches and appends it fresh on every attempt).</summary>
    public sealed class SseStreamRequest
    {
        public string Url { get; set; }
        public IDictionary<string, string> Headers { get; set; }
        public Func<string> TokenProvider { get; set; }
    }

    /// <summary>An established stream connection: status code + headers (implementations normalize keys to lowercase) + line-by-line reads (null at end of stream).</summary>
    public abstract class SseStreamConnection : IDisposable
    {
        public int StatusCode { get; set; }
        public IDictionary<string, string> Headers { get; set; }

        /// <summary>Reads one line (without the line terminator); null at end of stream (connection closed); network interruption throws TransportException.</summary>
        public abstract Task<string> ReadLineAsync(CancellationToken cancellationToken);

        public abstract void Dispose();
    }

    /// <summary>Platform wiring surface: a single connection attempt (network failure throws TransportException; dispatches by response code once connected).</summary>
    public interface ISseSource
    {
        Task<SseStreamConnection> ConnectAsync(SseStreamRequest request, CancellationToken cancellationToken);
    }

    /// <summary>Channel close reason (consumed by onClosed).</summary>
    public static class SseStreamCloseReasons
    {
        public const string CapabilityDisabled = "capability_disabled";
        public const string Unauthenticated = "unauthenticated";
        public const string Stopped = "stopped";
        public const string Disconnected = "disconnected";
    }

    /// <summary>Reconnect backoff (pure function): base * 2^(attempt-1) capped at max; Retry-After (milliseconds) takes precedence.</summary>
    public static class SseBackoff
    {
        public static int DelayMs(int attempt, int retryAfterMs, int baseMs, int maxMs)
        {
            if (retryAfterMs > 0)
            {
                return retryAfterMs; // contract semantics rule 3: the Retry-After header takes precedence
            }
            if (attempt < 1)
            {
                attempt = 1;
            }
            maxMs = Math.Max(maxMs, 1);
            var d = Math.Min(Math.Max(baseMs, 1), maxMs);
            for (var i = 0; i < attempt - 1 && d < maxMs; i++)
            {
                d = Math.Min(d * 2, maxMs);
            }
            return d;
        }
    }
}
