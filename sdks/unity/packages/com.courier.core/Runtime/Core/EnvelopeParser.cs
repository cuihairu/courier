// L2 Core: response envelope parsing (contract primitives.md Frozen v1).
// Success {"data":...}; failure {"error":{code,message,retryable},"traceId":...}; the two are mutually exclusive.
// Unknown fields are tolerated; unknown error codes are tolerated (TypedCode=null, wire code preserved, fallback branch).
using System.Collections.Generic;

namespace Courier.Core
{
    /// <summary>Envelope parse result: Data and Error are mutually exclusive.</summary>
    public sealed class EnvelopeResult
    {
        public string DataJson { get; }
        public CourierError Error { get; }

        public bool IsSuccess { get { return Error == null; } }

        public EnvelopeResult(string dataJson, CourierError error)
        {
            DataJson = dataJson;
            Error = error;
        }
    }

    public static class EnvelopeParser
    {
        public static EnvelopeResult Parse(TransportResponse response)
        {
            // Network/gateway failures may carry no JSON body (raw 5xx from the gateway, dropped connection).
            if (string.IsNullOrWhiteSpace(response.Body))
            {
                var fallback = new CourierError(
                    WireOf(response.StatusCode),
                    "empty response body (HTTP " + response.StatusCode + ")",
                    response.StatusCode >= 500 || response.StatusCode == 429,
                    response.StatusCode, null, RetryAfterOf(response.Headers));
                return new EnvelopeResult(null, fallback);
            }

            Newtonsoft.Json.Linq.JToken token;
            using (var reader = new Newtonsoft.Json.JsonTextReader(new System.IO.StringReader(response.Body)))
            {
                // Keep RFC3339 timestamps verbatim (JToken.Parse rewrites dates by default; the contract requires the original millisecond-precision UTC text).
                reader.DateParseHandling = Newtonsoft.Json.DateParseHandling.None;
                token = Newtonsoft.Json.Linq.JToken.ReadFrom(reader);
            }

            var error = token["error"];
            if (error != null)
            {
                var courierError = new CourierError(
                    (string)error["code"] ?? "",
                    (string)error["message"] ?? "",
                    (bool?)error["retryable"] ?? false,
                    response.StatusCode,
                    (string)token["traceId"],
                    RetryAfterOf(response.Headers));
                return new EnvelopeResult(null, courierError);
            }

            var data = token["data"];
            return new EnvelopeResult(data == null ? "{}" : data.ToString(Newtonsoft.Json.Formatting.None), null);
        }

        /// <summary>Fallback wire code when there is no envelope (errors.md HTTP mapping).</summary>
        static string WireOf(int statusCode)
        {
            switch (statusCode)
            {
                case 400: return "COMMON_INVALID_ARGUMENT";
                case 401: return "COMMON_UNAUTHENTICATED";
                case 403: return "COMMON_PERMISSION_DENIED";
                case 404: return "COMMON_NOT_FOUND";
                case 429: return "RATE_LIMITED";
                case 501: return "COMMON_CAPABILITY_DISABLED";
                case 503: return "COMMON_UNAVAILABLE";
                default: return "COMMON_INTERNAL";
            }
        }

        static int? RetryAfterOf(IDictionary<string, string> headers)
        {
            if (headers == null) return null;
            string v;
            if (!headers.TryGetValue("Retry-After", out v) && !headers.TryGetValue("Retry-After".ToLowerInvariant(), out v))
            {
                return null;
            }
            int seconds;
            return int.TryParse(v, out seconds) ? (int?)seconds : null;
        }
    }
}
