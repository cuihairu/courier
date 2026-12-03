// F36 marquee text composition (pure C#, no UnityEngine - dotnet testable, same rules as BrandingCatalog).
// Zero new contracts: severity=CRITICAL announcements, one "title: body" each, joined with "  |  " into a single-line scrolling text;
// no CRITICAL returns null (callers must not flash an empty marquee).
using System.Collections.Generic;
using Courier.Service;

namespace Courier.UI
{
    public static class AnnouncementText
    {
        /// <summary>Marquee text: CRITICAL announcements only; returns null when there is no match.</summary>
        public static string FormatMarquee(IReadOnlyList<AnnouncementDto> items)
        {
            if (items == null || items.Count == 0)
            {
                return null;
            }
            string joined = null;
            foreach (var item in items)
            {
                if (item == null || item.Severity != "CRITICAL")
                {
                    continue;
                }
                var row = item.Title + ": " + item.Body;
                joined = joined == null ? row : joined + "  |  " + row;
            }
            return joined;
        }
    }
}
