// Batch 6 UI package first drop: customer-service page panel skeleton (todo batch 6 "customer-service page").
// Session flow: file a ticket -> append messages -> sense agent replies.
// Realtime sensing: the game side wires the messages channel (SSE, with
// support.ticket_replied parsed out by SseParser) into NotifyTicketReplied -> the panel re-fetches the detail;
// when the channel is unavailable the host may skip wiring it, since the panel still has polling / manual refresh as a fallback (contract poll-fallback semantics).
using System;
using System.Threading;
using System.Threading.Tasks;
using Courier.Service;
using UnityEngine;

namespace Courier.UI
{
    public sealed class CustomerServicePanel : MonoBehaviour
    {
        /// <summary>Branding default label (may be overridden remotely once the M3 Config channel is wired).</summary>
        public const string DefaultTitle = "客服";

        [Tooltip("宿主装配:与登录后的 CourierClient 同生命周期")]
        public CourierServices Services;
        public string BrandTitle = DefaultTitle;

        /// <summary>Render outlet: detail (ticket + messages in ascending order) handed to the game-side widgets.</summary>
        public event Action<TicketDetailDto> DetailRendered;

        /// <summary>Error outlet: typed error code handed to the game side for prompts (RATE_LIMITED/CLOSED and similar branches).</summary>
        public event Action<string> ErrorRendered;

        string _currentTicketId;

        /// <summary>The ticket currently watched by the panel (used to decide on SSE re-fetch).</summary>
        public string CurrentTicketId { get { return _currentTicketId; } }

        /// <summary>Brand fallback-chain title: remote productName -> host BrandTitle -> built-in default
        /// (contract branding.md "fallback rules"; consumed in the UI package).</summary>
        public string ResolveTitle()
        {
            string remote;
            return BrandingCatalog.TryGetString("productName", out remote) &&
                !string.IsNullOrEmpty(remote) ? remote : BrandTitle;
        }

        /// <summary>Support entry label text: branding supportEntry.label -> Courier default label.</summary>
        public string SupportEntryLabel
        {
            get { return BrandingCatalog.GetSupportLabel(); }
        }

        /// <summary>File a ticket and open it. category is optional (server defaults to OTHER).</summary>
        public async Task OpenTicketAsync(string title, string body, string category,
            CancellationToken ct)
        {
            if (Services == null)
            {
                return;
            }
            try
            {
                var ticket = await Services.Support.CreateTicketAsync(
                    new CreateTicketRequest { Title = title, Body = body, Category = category }, ct);
                await LoadTicketAsync(ticket.Id, ct);
            }
            catch (CourierException ex)
            {
                ErrorRendered?.Invoke(ex.Error.WireCode);
            }
        }

        /// <summary>Fetch the ticket detail and render it (manual refresh / polling fallback go here).</summary>
        public async Task LoadTicketAsync(string ticketId, CancellationToken ct)
        {
            if (Services == null)
            {
                return;
            }
            _currentTicketId = ticketId;
            try
            {
                var detail = await Services.Support.GetTicketAsync(ticketId, ct);
                DetailRendered?.Invoke(detail);
            }
            catch (CourierException ex)
            {
                ErrorRendered?.Invoke(ex.Error.WireCode);
            }
        }

        /// <summary>The player appends a message; the detail is re-fetched on success. CLOSED ticket -> SUPPORT_TICKET_CLOSED on the error outlet.</summary>
        public async Task SendMessageAsync(string body, CancellationToken ct)
        {
            if (Services == null || string.IsNullOrEmpty(_currentTicketId))
            {
                return;
            }
            try
            {
                await Services.Support.AppendMessageAsync(_currentTicketId, body, ct);
                await LoadTicketAsync(_currentTicketId, ct);
            }
            catch (CourierException ex)
            {
                ErrorRendered?.Invoke(ex.Error.WireCode);
            }
        }

        /// <summary>FAQ lookup (empty keyword = popular questions); hits are rendered as question/answer text outside the detail outlet.</summary>
        public async Task<string> SearchFaqAsync(string keyword, CancellationToken ct)
        {
            if (Services == null)
            {
                return "";
            }
            var page = await Services.Support.FaqAsync(keyword, 10, ct);
            if (page.Items == null || page.Items.Count == 0)
            {
                return "(无匹配问题)";
            }
            var sb = new System.Text.StringBuilder();
            foreach (var faq in page.Items)
            {
                sb.Append("Q: ").Append(faq.Question).Append('\n')
                  .Append("A: ").Append(faq.Answer).Append('\n');
            }
            return sb.ToString();
        }

        /// <summary>Callback entry for the messages channel: call it when the game side parses support.ticket_replied;
        /// the panel re-fetches the current ticket automatically (realtime face of the poll-fallback semantics).</summary>
        public async void NotifyTicketReplied(string ticketId)
        {
            if (ticketId != _currentTicketId || Services == null)
            {
                return;
            }
            await LoadTicketAsync(ticketId, CancellationToken.None);
        }
    }
}
