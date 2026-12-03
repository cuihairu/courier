// L2 Core: retry and timeout (errors.md: retryable=true may be retried automatically with backoff, honouring Retry-After).
// Only "retryable errors" are retried: network exceptions, 5xx, 429; idempotency is guaranteed by the caller (read operations are retryable by default).
using System;

namespace Courier.Core
{
    public sealed class RetryPolicy
    {
        public int MaxAttempts { get; }
        public TimeSpan BaseDelay { get; }
        public TimeSpan MaxDelay { get; }

        public static readonly RetryPolicy Default = new RetryPolicy(3, TimeSpan.FromMilliseconds(300), TimeSpan.FromSeconds(5));

        public RetryPolicy(int maxAttempts, TimeSpan baseDelay, TimeSpan maxDelay)
        {
            MaxAttempts = maxAttempts < 1 ? 1 : maxAttempts;
            BaseDelay = baseDelay;
            MaxDelay = maxDelay;
        }

        /// <summary>Whether to retry after the attempt-th failure (attempt counted from 1); delay is the suggested wait duration.</summary>
        public bool ShouldRetry(int attempt, CourierError error, out TimeSpan delay)
        {
            if (attempt >= MaxAttempts || error == null || !error.Retryable)
            {
                delay = TimeSpan.Zero;
                return false;
            }
            // Exponential backoff: base * 2^(attempt-1), capped at MaxDelay.
            var backoff = TimeSpan.FromMilliseconds(BaseDelay.TotalMilliseconds * Math.Pow(2, attempt - 1));
            if (backoff > MaxDelay) backoff = MaxDelay;
            // The server supplied Retry-After: follow it (still not exceeding MaxDelay).
            if (error.RetryAfterSeconds.HasValue)
            {
                var server = TimeSpan.FromSeconds(error.RetryAfterSeconds.Value);
                if (server > MaxDelay) server = MaxDelay;
                if (server > backoff) backoff = server;
            }
            delay = backoff;
            return true;
        }
    }
}
