// Batch 6 UI package debut: announcement panel skeleton (todo batch 6 "Announcement Board").
// Boundary: the package only orchestrates and produces plain text; control binding is handed to the game side via the ListRendered event,
// without hard-wiring a specific UI framework (UGUI/TMP/FairyGUI can all plug in).
// Brand customization: the title consumes the Branding contract - the default BrandTitle applies before the M3 freeze,
// overridden via host injection once the Config channel is live (reference research on the XDSDK UI-stripping approach).
using System;
using System.Collections.Generic;
using System.Threading;
using System.Threading.Tasks;
using Courier.Service;
using UnityEngine;

namespace Courier.UI
{
    public sealed class AnnouncementPanel : MonoBehaviour
    {
        /// <summary>Branding default title (can be overridden remotely once the M3 Config channel is connected).</summary>
        public const string DefaultTitle = "公告";

        [Tooltip("宿主装配:与登录后的 CourierClient 同生命周期")]
        public CourierServices Services;
        public string BrandTitle = DefaultTitle;
        [Tooltip("首页拉取条数(契约默认 20,最大 100)")]
        public int PageSize = 20;

        /// <summary>Render output: the game side subscribes and projects the text onto its target controls.</summary>
        public event Action<string> ListRendered;

        /// <summary>Marquee output (F36): callback with a single-line scrolling text when refresh hits a CRITICAL announcement.</summary>
        public event Action<string> MarqueeRendered;

        /// <summary>Analytics output: callbacks with the announcement id when a detail is opened (tracking belongs to the game).</summary>
        public event Action<string> AnnouncementOpened;

        CancellationTokenSource _cts;

        void OnEnable()
        {
            _cts = new CancellationTokenSource();
            _ = RefreshAsync(_cts.Token);
        }

        void OnDisable()
        {
            _cts?.Cancel();
            _cts?.Dispose();
            _cts = null;
        }

        /// <summary>Fetch visible announcements and render (pull-to-refresh also goes through here).</summary>
        public async Task RefreshAsync(CancellationToken ct)
        {
            if (Services == null)
            {
                return; // not wired: the panel stays silent, no throw - the UI skeleton may mount in a scene before services connect
            }
            var page = await Services.Announcements.ListAsync(PageSize, null, ct);
            ListRendered?.Invoke(Format(page.Items));
            var marquee = AnnouncementText.FormatMarquee(page.Items);
            if (marquee != null)
            {
                MarqueeRendered?.Invoke(marquee);
            }
        }

        /// <summary>View a detail: render one item's full text and callback its id.</summary>
        public async Task OpenAsync(string announcementId, CancellationToken ct)
        {
            if (Services == null)
            {
                return;
            }
            var dto = await Services.Announcements.GetAsync(announcementId, ct);
            AnnouncementOpened?.Invoke(dto.Id);
            ListRendered?.Invoke(ResolveTitle() + "\n" + Format(new List<AnnouncementDto> { dto }));
        }

        /// <summary>Brand fallback chain: remote productName → host BrandTitle → built-in default
        /// (contract branding.md "fallback rules"; the consumption point is the UI package).</summary>
        string ResolveTitle()
        {
            string remote;
            return BrandingCatalog.TryGetString("productName", out remote) &&
                !string.IsNullOrEmpty(remote) ? remote : BrandTitle;
        }

        string Format(List<AnnouncementDto> items)
        {
            if (items == null || items.Count == 0)
            {
                return ResolveTitle() + "\n(暂无公告)";
            }
            var sb = new System.Text.StringBuilder();
            sb.Append(ResolveTitle());
            foreach (var item in items)
            {
                sb.Append('\n').Append('[').Append(item.Severity).Append("] ")
                  .Append(item.Title).Append('\n').Append(item.Body);
            }
            return sb.ToString();
        }
    }
}
