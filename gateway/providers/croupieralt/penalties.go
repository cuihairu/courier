// Reporting and penalty appeals (support.md v1.1 "reporting and penalty appeals" section, F45) second implementation: verbatim-identical
// to croupier (adjudication and enforcement all on the admin plane; the projection source sits behind PenaltyStore; default unconfigured =
// fail-closed 501); the only heterogeneity point = the penalty list is paged with a keyset cursor (see the package doc).
package croupieralt

import (
	"errors"
	"net/http"
	"sort"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/cuihairu/courier/gateway/aggregation"
	"github.com/cuihairu/courier/gateway/auth"
	"github.com/cuihairu/courier/gateway/middleware"
)

// ErrAppealExists returned by the projection source: the penalty already has an appeal in progress (409 SUPPORT_APPEAL_EXISTS).
var ErrAppealExists = errors.New("appeal exists")

const maxReportDetailChars = 1000 // contract: detail ≤1000 chars

// report target types and reasons (contract-registered sets; the admin plane may extend them, clients tolerate unknown values).
var reportTargetTypes = map[string]bool{"PLAYER": true, "MESSAGE": true, "TICKET": true}
var reportReasons = map[string]bool{
	"CHEATING": true, "ABUSE": true, "SPAM": true, "INAPPROPRIATE": true, "OTHER": true,
}

// reportRequest the report request body (contract support.md F45).
type reportRequest struct {
	TargetType string `json:"targetType"`
	TargetID   string `json:"targetId"`
	Reason     string `json:"reason"`
	Detail     string `json:"detail"`
}

// reportDTO the report-acceptance response data: only the id (progress is never fed back to the reporter, an anti-harassment design).
type reportDTO struct {
	ID string `json:"id"`
}

// appealDTO the appeal state (contract support.md F45).
type appealDTO struct {
	State       string `json:"state"`
	SubmittedAt string `json:"submittedAt"`
	DecidedAt   string `json:"decidedAt,omitempty"`
}

// penaltyDTO the penalty projection (contract support.md F45); reason is player-facing and carries no internal or agent information.
type penaltyDTO struct {
	ID        string     `json:"id"`
	Type      string     `json:"type"`
	Reason    string     `json:"reason"`
	State     string     `json:"state"`
	IssuedAt  string     `json:"issuedAt"`
	ExpiresAt string     `json:"expiresAt,omitempty"`
	Appeal    *appealDTO `json:"appeal,omitempty"`
}

type penaltyPageDTO struct {
	Items      []penaltyDTO `json:"items"`
	NextCursor string       `json:"nextCursor"`
}

// PenaltyItem an admin-plane projection row (timestamps are formatted uniformly by the gateway; the gateway does not interpret type/reason semantics).
type PenaltyItem struct {
	ID        string
	Type      string
	Reason    string
	State     string
	IssuedAt  time.Time
	ExpiresAt *time.Time
	Appeal    *AppealItem
}

type AppealItem struct {
	State       string
	SubmittedAt time.Time
	DecidedAt   *time.Time
}

// PenaltyStore the penalty projection source: the admin plane issues penalties and decides appeals, while the gateway does a
// read-only projection plus the appeal entry point. Implementations plug in the croupier's internal admin plane or the integrator's risk system.
type PenaltyStore interface {
	// List returns all of the player's penalties (issuedAt descending; paging is completed locally by the gateway).
	List(owner string) []PenaltyItem
	// Get one penalty; ok=false is uniformly normalized to 404 SUPPORT_PENALTY_NOT_FOUND (no existence leak).
	Get(owner, penaltyID string) (PenaltyItem, bool)
	// Appeal registers an appeal; ErrAppealExists = an appeal is already in progress.
	Appeal(owner, penaltyID string) (PenaltyItem, error)
}

// reportRecord a report registration row (consumed by the admin plane; the player side has no read endpoint).
type reportRecord struct {
	id         string
	owner      string
	targetType string
	targetID   string
	reason     string
	detail     string
	createdAt  time.Time
}

// handleReport POST /v1/support/reports (Bearer): accepts the report and returns its id.
func (p *SupportProvider) handleReport(w http.ResponseWriter, r *http.Request) {
	id, ok := auth.FromContext(r.Context())
	if !ok {
		p.writeUnauthenticated(w, r)
		return
	}
	var req reportRequest
	if !p.decode(w, r, &req) {
		return
	}
	if err := validReportRequest(req); err != nil {
		p.writeInvalid(w, r, err.Error())
		return
	}
	now := p.clock()
	reportID, err := newUUIDv7(now)
	if err != nil {
		p.writeError(w, middleware.TraceID(r.Context()),
			aggregation.CodeInternal, "internal error")
		return
	}
	recID := "rpt_" + reportID
	p.mu.Lock()
	p.reports = append(p.reports, reportRecord{
		id: recID, owner: id.AccountID,
		targetType: req.TargetType, targetID: req.TargetID,
		reason: req.Reason, detail: req.Detail, createdAt: now,
	})
	p.mu.Unlock()
	aggregation.WriteData(w, reportDTO{ID: recID})
}

// handleListPenalties GET /v1/support/penalties (Bearer): my penalties (issuedAt descending,
// keyset-cursor paging — heterogeneity face).
func (p *SupportProvider) handleListPenalties(w http.ResponseWriter, r *http.Request) {
	id, ok := auth.FromContext(r.Context())
	if !ok {
		p.writeUnauthenticated(w, r)
		return
	}
	if p.penalties == nil { // projection source not configured: fail-closed
		p.writeError(w, middleware.TraceID(r.Context()),
			aggregation.CodeCapabilityDisabled, "penalty projection not configured")
		return
	}
	limit, anchor, err := pageParams(r)
	if err != nil {
		p.writeInvalid(w, r, err.Error())
		return
	}
	all := sortPenalties(p.penalties.List(id.AccountID))
	start := 0
	if anchor.id != "" {
		start = len(all) // anchor invalidated → empty page (same shape as the read-side offset going out of range)
		for i, it := range all {
			if it.ID == anchor.id && it.IssuedAt.UnixMilli() == anchor.ms {
				start = i + 1
				break
			}
		}
	}
	end := start + limit
	if end > len(all) {
		end = len(all)
	}
	page := make([]penaltyDTO, 0, limit)
	for _, it := range all[start:end] {
		page = append(page, penaltyDTOOf(it))
	}
	var next string
	if end < len(all) && end > start {
		next = strconv.FormatInt(all[end-1].IssuedAt.UnixMilli(), 10) + "|" + all[end-1].ID
	}
	aggregation.WriteData(w, penaltyPageDTO{Items: page, NextCursor: next})
}

// handleGetPenalty GET /v1/support/penalties/{penaltyId} (Bearer): the detail, including the appeal state;
// not the caller's own / nonexistent is uniformly 404 SUPPORT_PENALTY_NOT_FOUND (no existence leak).
func (p *SupportProvider) handleGetPenalty(w http.ResponseWriter, r *http.Request, penaltyID string) {
	id, ok := auth.FromContext(r.Context())
	if !ok {
		p.writeUnauthenticated(w, r)
		return
	}
	if p.penalties == nil {
		p.writeError(w, middleware.TraceID(r.Context()),
			aggregation.CodeCapabilityDisabled, "penalty projection not configured")
		return
	}
	item, found := p.penalties.Get(id.AccountID, penaltyID)
	if !found {
		p.writeError(w, middleware.TraceID(r.Context()),
			aggregation.CodeSupportPenaltyNotFound, "penalty not found")
		return
	}
	aggregation.WriteData(w, penaltyDTOOf(item))
}

// handleAppeal POST /v1/support/penalties/{penaltyId}/appeal (Bearer):
// at most one appeal in progress per penalty; already present → 409 SUPPORT_APPEAL_EXISTS.
func (p *SupportProvider) handleAppeal(w http.ResponseWriter, r *http.Request, penaltyID string) {
	id, ok := auth.FromContext(r.Context())
	if !ok {
		p.writeUnauthenticated(w, r)
		return
	}
	if p.penalties == nil {
		p.writeError(w, middleware.TraceID(r.Context()),
			aggregation.CodeCapabilityDisabled, "penalty projection not configured")
		return
	}
	item, err := p.penalties.Appeal(id.AccountID, penaltyID)
	if err != nil {
		if errors.Is(err, ErrAppealExists) {
			p.writeError(w, middleware.TraceID(r.Context()),
				aggregation.CodeSupportAppealExists, "appeal already exists")
			return
		}
		p.writeError(w, middleware.TraceID(r.Context()),
			aggregation.CodeSupportPenaltyNotFound, "penalty not found")
		return
	}
	aggregation.WriteData(w, penaltyDTOOf(item))
}

// penaltyDTOOf projection row → wire DTO (timestamps at uniform millisecond precision; a nil pointer = the field is omitted).
func penaltyDTOOf(it PenaltyItem) penaltyDTO {
	dto := penaltyDTO{
		ID: it.ID, Type: it.Type, Reason: it.Reason, State: it.State,
		IssuedAt: formatMilli(it.IssuedAt),
	}
	if it.ExpiresAt != nil {
		dto.ExpiresAt = formatMilli(*it.ExpiresAt)
	}
	if it.Appeal != nil {
		dto.Appeal = &appealDTO{
			State: it.Appeal.State, SubmittedAt: formatMilli(it.Appeal.SubmittedAt),
		}
		if it.Appeal.DecidedAt != nil {
			dto.Appeal.DecidedAt = formatMilli(*it.Appeal.DecidedAt)
		}
	}
	return dto
}

// validReportRequest parameter validation (contract: targetType/reason from the registered sets; targetId non-empty;
// detail ≤1000 chars).
func validReportRequest(req reportRequest) error {
	if !reportTargetTypes[req.TargetType] {
		return errInvalid("targetType 须为 PLAYER/MESSAGE/TICKET")
	}
	if req.TargetID == "" {
		return errInvalid("targetId 必填")
	}
	if !reportReasons[req.Reason] {
		return errInvalid("reason 须为 CHEATING/ABUSE/SPAM/INAPPROPRIATE/OTHER")
	}
	if utf8.RuneCountInString(req.Detail) > maxReportDetailChars {
		return errInvalid("detail 超 1000 字符")
	}
	return nil
}

// sortPenalties sorts the projection rows (heterogeneity face): a stable total order of (issuedAt ms descending, id ascending),
// matching the keyset-cursor anchors (the read-time default implementation uses the same sort key, issuedAt descending; the within-millisecond order is contract-unspecified).
func sortPenalties(all []PenaltyItem) []PenaltyItem {
	sort.Slice(all, func(i, j int) bool {
		if !all[i].IssuedAt.Equal(all[j].IssuedAt) {
			return all[i].IssuedAt.After(all[j].IssuedAt)
		}
		return all[i].ID < all[j].ID
	})
	return all
}
