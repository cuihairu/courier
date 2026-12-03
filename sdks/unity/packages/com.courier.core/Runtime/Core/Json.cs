// L2 Core: JSON wire-format policy. Newtonsoft.Json (supplied on the Unity side via com.unity.nuget.newtonsoft-json;
// dotnet tests use the same NuGet package). camelCase contract keys are mapped uniformly by the resolver;
// unknown fields are tolerated (contract versioning.md: unknown fields must be tolerated) = Newtonsoft default behaviour.
using Newtonsoft.Json;
using Newtonsoft.Json.Serialization;

namespace Courier.Core
{
    public static class Json
    {
        public static readonly JsonSerializerSettings Settings = new JsonSerializerSettings
        {
            ContractResolver = new CamelCasePropertyNamesContractResolver(),
            NullValueHandling = NullValueHandling.Ignore,   // an omitted optional field means unset (contract primitives.md)
            DefaultValueHandling = DefaultValueHandling.Ignore,
            // RFC3339 time strings are kept verbatim (contract: millisecond-precision UTC, parsed again on the client side; no Date round-trip rewriting).
            DateParseHandling = DateParseHandling.None
        };

        public static string Serialize(object value)
        {
            return JsonConvert.SerializeObject(value, Settings);
        }

        public static T Deserialize<T>(string json)
        {
            return JsonConvert.DeserializeObject<T>(json, Settings);
        }
    }
}
