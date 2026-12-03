// L2 Core: API client -- builds the scope headers, sends requests, parses the envelope, retries per RetryPolicy,
// and on AUTH_TOKEN_EXPIRED replays once after rotating the token via RefreshHook (automatic refresh, contract auth.md).
using System;
using System.Collections.Generic;
using System.Threading;
using System.Threading.Tasks;

namespace Courier.Core
{
    public sealed class ApiClient
    {
        const int DefaultTimeoutMs = 10000;

        readonly CourierConfig _config;
        readonly ITransport _transport;
        readonly RetryPolicy _retry;

        /// <summary>Fetches the access token per request (automatically the new value after rotation); null = anonymous request.</summary>
        public Func<string> AccessTokenProvider { get; set; }

        /// <summary>Tries to refresh when the access token expired (AUTH_TOKEN_EXPIRED); returning true replays the request once.</summary>
        public Func<Task<bool>> RefreshHook { get; set; }

        public ApiClient(CourierConfig config, ITransport transport, RetryPolicy retry)
        {
            _config = config;
            _transport = transport;
            _retry = retry ?? RetryPolicy.Default;
        }

        /// <summary>Sends the request and unwraps the envelope; returns the raw JSON of data; throws CourierException on failure.</summary>
        public async Task<string> SendAsync(string method, string path, object body,
            bool withAuth, CancellationToken cancellationToken)
        {
            var headers = new Dictionary<string, string>
            {
                { ScopeHeaders.GameId, _config.GameId },
                { ScopeHeaders.Env, _config.Env }
            };
            var token = withAuth && AccessTokenProvider != null ? AccessTokenProvider() : null;
            if (withAuth && string.IsNullOrEmpty(token))
            {
                // Local pre-check: don't send the packet when unauthenticated (contract COMMON_UNAUTHENTICATED).
                throw new CourierException(CourierError.Unauthenticated("not authenticated"));
            }
            if (!string.IsNullOrEmpty(token))
            {
                headers["Authorization"] = "Bearer " + token;
            }
            if (body != null)
            {
                headers["Content-Type"] = "application/json";
            }

            var request = new TransportRequest
            {
                Method = method,
                Url = _config.Endpoint.TrimEnd('/') + path,
                Headers = headers,
                JsonBody = body == null ? null : Json.Serialize(body),
                TimeoutMs = DefaultTimeoutMs
            };

            var refreshed = false;
            for (int attempt = 1; ; attempt++)
            {
                CourierError error;
                try
                {
                    var response = await _transport.SendAsync(request, cancellationToken).ConfigureAwait(false);
                    var result = EnvelopeParser.Parse(response);
                    if (result.IsSuccess)
                    {
                        return result.DataJson;
                    }
                    error = result.Error;
                }
                catch (TransportException e)
                {
                    error = CourierError.Unavailable("transport failed: " + e.Message);
                }

                // Access token expired: refresh once and replay (does not count against the backoff retry budget).
                if (error.WireCode == "AUTH_TOKEN_EXPIRED" && RefreshHook != null && !refreshed)
                {
                    refreshed = true;
                    if (await RefreshHook().ConfigureAwait(false))
                    {
                        token = AccessTokenProvider != null ? AccessTokenProvider() : null;
                        if (!string.IsNullOrEmpty(token))
                        {
                            headers["Authorization"] = "Bearer " + token;
                        }
                        attempt--;
                        continue;
                    }
                    throw new CourierException(error);
                }

                TimeSpan delay;
                if (_retry.ShouldRetry(attempt, error, out delay))
                {
                    if (delay > TimeSpan.Zero)
                    {
                        await Task.Delay(delay, cancellationToken).ConfigureAwait(false);
                    }
                    continue;
                }
                throw new CourierException(error);
            }
        }
    }
}
