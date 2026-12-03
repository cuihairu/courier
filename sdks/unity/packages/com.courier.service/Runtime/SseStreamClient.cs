// L3 messages streaming transport orchestration (pure logic, no platform references): the contract messages.md
// GET /v1/messages/stream long-connection client. Platform network details live in the ISseSource implementation
// (Unity wiring in core Adapter/UnityWebRequestSseSource.cs); this file handles reconnect orchestration:
// 501 → capability_disabled (degrade to pull-only polling, no retry), 401 → unauthenticated,
// both terminal states are finalized via onClosed; disconnects reconnect with exponential backoff (SseBackoff, starting at 1s, cap 60s,
// Retry-After seconds header takes precedence); a connection that delivered events resets backoff on disconnect (healthy connection != failed connection);
// CancellationToken for a clean stop; Authorization is fetched fresh from the token provider on each attempt
// (contract: new connections are validated against the current token); lines are fed to SseParser one by one, unknown events tolerated.
using System;
using System.Collections.Generic;
using System.Threading;
using System.Threading.Tasks;
using Courier.Core;

namespace Courier.Service
{
    public sealed class SseStreamClient
    {
        readonly ISseSource _source;

        public int BackoffBaseMs { get; set; } = 1000;
        public int BackoffMaxMs { get; set; } = 60000;

        /// <summary>Backoff milliseconds computed before the last reconnect (diagnostics/test observation surface; includes the Retry-After precedence value).</summary>
        public int LastDelayMs { get; private set; }

        public SseStreamClient(ISseSource source)
        {
            _source = source ?? throw new ArgumentNullException(nameof(source));
        }

        /// <summary>Long-connection loop: runs until ct is cancelled or a terminal state (501/401) is reached. onEvent receives parsed frames, onClosed receives the closing reason.</summary>
        public async Task RunAsync(SseStreamRequest request, Action<SseEvent> onEvent,
            Action<string> onClosed, CancellationToken cancellationToken)
        {
            if (request == null)
            {
                throw new ArgumentNullException(nameof(request));
            }
            var attempt = 0;
            while (!cancellationToken.IsCancellationRequested)
            {
                var outcome = await AttemptOnceAsync(request, onEvent, cancellationToken).ConfigureAwait(false);
                if (outcome.Reason == SseStreamCloseReasons.Stopped)
                {
                    return;
                }
                if (outcome.Reason == SseStreamCloseReasons.CapabilityDisabled ||
                    outcome.Reason == SseStreamCloseReasons.Unauthenticated)
                {
                    onClosed?.Invoke(outcome.Reason);
                    return;
                }
                attempt = outcome.Healthy ? 0 : attempt + 1;
                LastDelayMs = SseBackoff.DelayMs(attempt, outcome.RetryAfterMs, BackoffBaseMs, BackoffMaxMs);
                if (LastDelayMs > 0)
                {
                    try
                    {
                        await Task.Delay(LastDelayMs, cancellationToken).ConfigureAwait(false);
                    }
                    catch (OperationCanceledException)
                    {
                        return;
                    }
                }
            }
        }

        async Task<Attempt> AttemptOnceAsync(SseStreamRequest request, Action<SseEvent> onEvent,
            CancellationToken ct)
        {
            var conn = await ConnectSafeAsync(request, ct).ConfigureAwait(false);
            if (conn == null)
            {
                return Attempt.Disconnected();
            }
            var headers = Lowercased(conn.Headers);
            var code = conn.StatusCode;
            var retryAfterMs = ParseRetryAfterMs(headers);
            if (code == 501)
            {
                conn.Dispose();
                return Attempt.Terminal(SseStreamCloseReasons.CapabilityDisabled);
            }
            if (code == 401)
            {
                conn.Dispose();
                return Attempt.Terminal(SseStreamCloseReasons.Unauthenticated);
            }
            var healthy = false;
            if (code == 200)
            {
                var parser = new SseParser();
                try
                {
                    while (true)
                    {
                        ct.ThrowIfCancellationRequested();
                        var line = await conn.ReadLineAsync(ct).ConfigureAwait(false);
                        if (line == null)
                        {
                            break; // end of stream = disconnect, take the reconnect path
                        }
                        var evt = parser.FeedLine(line);
                        if (evt != null)
                        {
                            healthy = true;
                            onEvent?.Invoke(evt);
                        }
                    }
                }
                catch (OperationCanceledException)
                {
                    conn.Dispose();
                    return Attempt.Stopped();
                }
                catch (TransportException)
                {
                    // disconnect mid-stream: take the reconnect path
                }
            }
            conn.Dispose();
            return new Attempt
            {
                Reason = SseStreamCloseReasons.Disconnected,
                Healthy = healthy,
                RetryAfterMs = retryAfterMs
            };
        }

        async Task<SseStreamConnection> ConnectSafeAsync(SseStreamRequest request, CancellationToken ct)
        {
            var headers = new Dictionary<string, string>();
            if (request.Headers != null)
            {
                foreach (var kv in request.Headers)
                {
                    headers[kv.Key] = kv.Value;
                }
            }
            if (request.TokenProvider != null)
            {
                var token = request.TokenProvider() ?? "";
                if (token.Length > 0)
                {
                    headers["Authorization"] = "Bearer " + token; // fetched fresh per connection (contract: new connections are validated against the current token)
                }
            }
            var attemptRequest = new SseStreamRequest
            {
                Url = request.Url,
                Headers = headers,
                TokenProvider = request.TokenProvider
            };
            try
            {
                return await _source.ConnectAsync(attemptRequest, ct).ConfigureAwait(false);
            }
            catch (OperationCanceledException)
            {
                return null;
            }
            catch (TransportException)
            {
                return null; // network failure = disconnect semantics, take the backoff reconnect path
            }
        }

        static IDictionary<string, string> Lowercased(IDictionary<string, string> headers)
        {
            var outHeaders = new Dictionary<string, string>();
            if (headers != null)
            {
                foreach (var kv in headers)
                {
                    outHeaders[kv.Key.ToLowerInvariant()] = kv.Value;
                }
            }
            return outHeaders;
        }

        static int ParseRetryAfterMs(IDictionary<string, string> headers)
        {
            if (headers != null && headers.TryGetValue("retry-after", out var value))
            {
                return int.TryParse(value.Trim(), out var seconds) && seconds > 0 ? seconds * 1000 : 0;
            }
            return 0;
        }

        sealed class Attempt
        {
            public string Reason { get; set; }
            public bool Healthy { get; set; }
            public int RetryAfterMs { get; set; }

            public static Attempt Disconnected()
            {
                return new Attempt { Reason = SseStreamCloseReasons.Disconnected };
            }

            public static Attempt Terminal(string reason)
            {
                return new Attempt { Reason = reason };
            }

            public static Attempt Stopped()
            {
                return new Attempt { Reason = SseStreamCloseReasons.Stopped };
            }
        }
    }
}
