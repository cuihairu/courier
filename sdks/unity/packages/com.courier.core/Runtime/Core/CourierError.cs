// L2 Core: error normalization (errors.md) -- the same wire code maps to the same enum and retry semantics on every platform.
// code is the sole basis for client-side branching; message is for humans and must not be used for branching (errors.md).
namespace Courier.Core
{
    /// <summary>Normalized contract error.</summary>
    public sealed class CourierError
    {
        /// <summary>Wire code (e.g. AUTH_TOKEN_EXPIRED); unknown codes are tolerated, branching falls back.</summary>
        public string WireCode { get; }

        /// <summary>Typed enum; null for unknown codes (callers fall back on WireCode).</summary>
        public Contract.ErrorCode? TypedCode { get; }

        public string Message { get; }
        public bool Retryable { get; }
        public int Http { get; }

        /// <summary>traceId of the failed response body; clients attach it when reporting issues (contract primitives.md).</summary>
        public string TraceId { get; }

        /// <summary>Retry-After response header (seconds); provided by the server in scenarios like 429.</summary>
        public int? RetryAfterSeconds { get; }

        public CourierError(string wireCode, string message, bool retryable, int http,
            string traceId, int? retryAfterSeconds)
        {
            WireCode = wireCode;
            Contract.ErrorCode typed;
            TypedCode = Contract.ErrorSpecs.TryParse(wireCode, out typed) ? (Contract.ErrorCode?)typed : null;
            Message = message;
            Retryable = retryable;
            Http = http;
            TraceId = traceId;
            RetryAfterSeconds = retryAfterSeconds;
        }

        public static CourierError InvalidArgument(string message)
        {
            return new CourierError(Contract.ErrorSpecs.All[(int)Contract.ErrorCode.CommonInvalidArgument].Wire,
                message, false, 400, null, null);
        }

        public static CourierError Unavailable(string message)
        {
            return new CourierError(Contract.ErrorSpecs.All[(int)Contract.ErrorCode.CommonUnavailable].Wire,
                message, true, 503, null, null);
        }

        public static CourierError Unauthenticated(string message)
        {
            return new CourierError("COMMON_UNAUTHENTICATED", message, false, 401, null, null);
        }

        public override string ToString()
        {
            return WireCode + " (" + Http + ", retryable=" + (Retryable ? "true" : "false") + "): " + Message;
        }
    }

    /// <summary>SDK-wide exception: carries the normalized error; clients branch on Error.WireCode/TypedCode after catching it.</summary>
    public class CourierException : System.Exception
    {
        public CourierError Error { get; }

        public CourierException(CourierError error) : base(error.ToString())
        {
            Error = error;
        }
    }
}
