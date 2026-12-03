// Batch 9 UI package: assistant panel (M4, contract assistant.md "client requirements").
// QA flow: ask -> hit renders the answer as a verbatim snapshot; miss (not an error) -> transfer-to-human guidance:
// one click files a ticket through the support domain (title carries the [assistant] prefix), later agent replies travel the
// existing customer-service panel chain (support.ticket_replied realtime / poll fallback). Capability unwired (501->null) ->
// QueryFailed outlet, and the UI hides the entry point.
using System;
using System.Threading;
using System.Threading.Tasks;
using Courier.Service;
using UnityEngine;

namespace Courier.UI
{
    public sealed class AssistantPanel : MonoBehaviour
    {
        /// <summary>Branding default label (consumed in the UI package, same fallback chain as the other panels).</summary>
        public const string DefaultTitle = "助手";

        [Tooltip("宿主装配:与登录后的 CourierClient 同生命周期")]
        public CourierServices Services;
        public string BrandTitle = DefaultTitle;

        /// <summary>Render outlet: the answer entry on a hit; transferSuggested=true on a miss.</summary>
        public event Action<AssistantQueryDto> AnswerRendered;

        /// <summary>Transfer-to-human done: new ticket ID (the game side can jump to the customer-service panel).</summary>
        public event Action<string> TicketCreated;

        /// <summary>Error outlet: typed error code + capability unwired (null result).</summary>
        public event Action<string> QueryFailed;

        /// <summary>Brand fallback-chain title: remote productName -> host BrandTitle -> built-in default.</summary>
        public string ResolveTitle()
        {
            string remote;
            return BrandingCatalog.TryGetString("productName", out remote) &&
                !string.IsNullOrEmpty(remote) ? remote : BrandTitle;
        }

        /// <summary>Ask a question. A miss does not enter the error path: it renders a result with SuggestTransfer=true
        /// (contract: "a miss is not an error").</summary>
        public async Task AskAsync(string text, CancellationToken ct)
        {
            if (Services == null)
            {
                return;
            }
            try
            {
                var result = await Services.Assistant.QueryAsync(text, ct);
                if (result == null)
                {
                    QueryFailed?.Invoke("COMMON_CAPABILITY_DISABLED"); // contract: hide the entry point
                    return;
                }
                AnswerRendered?.Invoke(result);
            }
            catch (CourierException ex)
            {
                QueryFailed?.Invoke(ex.Error.WireCode);
            }
        }

        /// <summary>One-click transfer to human (call after a miss): files a ticket through the support domain, carrying the player's question into it.
        /// After the ticket is filed the agent side replies as usual; realtime awareness reuses the existing chain.</summary>
        public async Task TransferToHumanAsync(string question, CancellationToken ct)
        {
            if (Services == null)
            {
                return;
            }
            try
            {
                var ticket = await Services.Support.CreateTicketAsync(
                    new CreateTicketRequest
                    {
                        Title = Truncate("[助手] " + question, 120),
                        Body = question,
                    }, ct);
                TicketCreated?.Invoke(ticket.Id);
            }
            catch (CourierException ex)
            {
                QueryFailed?.Invoke(ex.Error.WireCode);
            }
        }

        static string Truncate(string s, int maxRunes)
        {
            if (s.Length <= maxRunes)
            {
                return s;
            }
            return s.Substring(0, maxRunes);
        }
    }
}
