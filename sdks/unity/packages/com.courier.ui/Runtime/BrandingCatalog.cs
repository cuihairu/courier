// M3 UI package brand catalog (contract branding.md: fallback rules live in the UI — Core/Service stay zero-interpretation).
// The host calls Apply at startup and when a branding.updated event arrives (hot switch: same version is ignored);
// panels read the current brand via Get*/TryGetString, and any missing field falls back to the Courier built-in default label.
using Courier.Service;
using Newtonsoft.Json.Linq;

namespace Courier.UI
{
    public static class BrandingCatalog
    {
        // Courier default labels (contract "fallback rules": built-in defaults when the whole capability is unwired or a field is missing).
        public const string DefaultCompanyName = "Courier";
        public const string DefaultProductTitle = "Courier";
        public const string DefaultPrimaryColor = "#4C8DFF";
        public const string DefaultSupportLabel = "联系客服";

        static BrandingDto _current;

        /// <summary>Currently effective brand version; -1 = never applied (all defaults).</summary>
        public static long Version { get; private set; } = -1L;

        /// <summary>Apply brand assets (hot-switch entry): null or a same version is ignored.</summary>
        public static void Apply(BrandingDto branding)
        {
            if (branding == null || branding.Version == Version)
            {
                return;
            }
            _current = branding;
            Version = branding.Version;
        }

        /// <summary>Read a string field (may be null) — consumers chain their own fallbacks on top.</summary>
        public static bool TryGetString(string field, out string value)
        {
            value = StringField(field);
            return value != null;
        }

        /// <summary>Company name (missing -> Courier default).</summary>
        public static string GetCompanyName()
        {
            return StringField("companyName") ?? DefaultCompanyName;
        }

        /// <summary>Product name (missing -> Courier default).</summary>
        public static string GetProductTitle()
        {
            return StringField("productName") ?? DefaultProductTitle;
        }

        /// <summary>Theme color (missing -> Courier default; #RRGGBB).</summary>
        public static string GetPrimaryColor()
        {
            var color = NestedString("theme", "primaryColor");
            return color ?? DefaultPrimaryColor;
        }

        /// <summary>Support entry label (missing -> Courier default).</summary>
        public static string GetSupportLabel()
        {
            var label = NestedString("supportEntry", "label");
            return label ?? DefaultSupportLabel;
        }

        /// <summary>Support entry URL (missing -> null, the consumer decides whether to hide the entry).</summary>
        public static string GetSupportUrl()
        {
            return NestedString("supportEntry", "url");
        }

        static string StringField(string field)
        {
            var token = Root(field);
            return token != null && token.Type == JTokenType.String
                ? token.ToObject<string>()
                : null;
        }

        static string NestedString(string parent, string field)
        {
            var root = Root(parent);
            if (root == null || root.Type != JTokenType.Object)
            {
                return null;
            }
            var token = root[field];
            return token != null && token.Type == JTokenType.String
                ? token.ToObject<string>()
                : null;
        }

        static JToken Root(string field)
        {
            if (_current == null || _current.Fields == null)
            {
                return null;
            }
            JToken token;
            return _current.Fields.TryGetValue(field, out token) ? token : null;
        }
    }
}
