// Batch 7 UI package: real-name list panel skeleton (todo batch 7 "masking rules land in UI").
// Boundaries same as the batch 6 dual panels: orchestration and text production live in-package, widget binding is handed to the game side via events.
// Red line: name/id number cross the submit transport exactly once — the panel never caches plaintext; display always goes
// through RealNameMask (the service package's unified rules); integrators must not invent their own.
// S2S reporting (playtime-report) is the integrator server's job; the panel does not touch it.
using System;
using System.Threading;
using System.Threading.Tasks;
using Courier.Service;
using UnityEngine;

namespace Courier.UI
{
    public sealed class RealNamePanel : MonoBehaviour
    {
        public enum DisplayState
        {
            Disabled,        // capability not enabled (null): hide the real-name entry
            Unverified,      // not yet submitted: guide into the real-name flow
            PendingReview,   // safe state: show "under review", do not guide a retry
            Verified,
            Rejected
        }

        [Tooltip("宿主装配:与登录后的 CourierClient 同生命周期")]
        public CourierServices Services;

        /// <summary>State render outlet (includes the masked display text).</summary>
        public event Action<DisplayState, string> StateRendered;

        /// <summary>Error outlet: typed error codes (argument/rate limit and the like) handed to the game side for prompts.</summary>
        public event Action<string> ErrorRendered;

        DisplayState _state = DisplayState.Unverified;
        string _lastSubmittedMasked; // keep only the masked fingerprint for display, never plaintext (red line)

        public DisplayState CurrentState { get { return _state; } }

        /// <summary>Refresh state (F27). Capability not enabled -> Disabled (hide the entry, no error).</summary>
        public async Task RefreshAsync(CancellationToken ct)
        {
            if (Services == null)
            {
                return;
            }
            var status = await Services.RealName.StatusAsync(ct); // null = not enabled
            if (status == null)
            {
                SetState(DisplayState.Disabled, "");
                return;
            }
            ApplyStatus(status);
        }

        /// <summary>Submit for verification (F27): name/id number live only within this call stack.
        /// PENDING_REVIEW is a safe state — no retry guidance and no pass-through of protected operations.</summary>
        public async Task SubmitAsync(string name, string idNumber, CancellationToken ct)
        {
            if (Services == null)
            {
                return;
            }
            try
            {
                var status = await Services.RealName.SubmitAsync(name, idNumber, ct);
                if (status == null)
                {
                    SetState(DisplayState.Disabled, "");
                    return;
                }
                _lastSubmittedMasked = RealNameMask.MaskName(name) + " " +
                    RealNameMask.MaskIdNumber(idNumber); // masked snapshot for display
                ApplyStatus(status);
            }
            catch (CourierException ex)
            {
                ErrorRendered?.Invoke(ex.Error.WireCode);
            }
        }

        /// <summary>Playable-window lookup (F28): when not playable the text carries nextWindowAt; no invented wording.</summary>
        public async Task<string> CurfewTextAsync(CancellationToken ct)
        {
            if (Services == null)
            {
                return "";
            }
            var curfew = await Services.RealName.CurfewAsync(ct);
            if (curfew == null)
            {
                return "";
            }
            return curfew.Playable ? "当前可玩"
                : "当前不可玩,下一可玩时段:" + curfew.NextWindowAt;
        }

        void ApplyStatus(RealNameStatusDto status)
        {
            switch (status.State)
            {
                case "VERIFIED":
                    SetState(DisplayState.Verified, "已实名" +
                        (status.IsMinor == true ? "(未成年)" : "") +
                        (_lastSubmittedMasked == null ? "" : "\n" + _lastSubmittedMasked));
                    break;
                case "PENDING_REVIEW":
                    SetState(DisplayState.PendingReview, "审核中");
                    break;
                case "REJECTED":
                    SetState(DisplayState.Rejected, "未通过,请核对后重新提交");
                    break;
                default:
                    SetState(DisplayState.Unverified, "未实名");
                    break;
            }
        }

        void SetState(DisplayState state, string text)
        {
            _state = state;
            StateRendered?.Invoke(state, text);
        }
    }
}
