package monitor

import (
	"net/http"
	"net/url"
	"time"

	"uptime-app/backend/internal/httpx"
	"uptime-app/backend/internal/store"
)

// CheckSummary describes the most recent observation for the monitor's current settings.
type CheckSummary struct {
	Revision      int64      `json:"revision"`
	Status        string     `json:"status" enums:"inactive,pending,up,down,blocked"`
	LastCheckedAt *time.Time `json:"last_checked_at"`
	HTTPStatus    *int       `json:"http_status"`
	CheckError    string     `json:"check_error,omitempty"`
}

// MonitorStatus identifies a monitor and its latest observation.
type MonitorStatus struct {
	ID uint64 `json:"id"`
	CheckSummary
}

// Availability contains the UTC window and its populated buckets, ordered by time.
type Availability struct {
	Revision      int64                      `json:"revision"`
	BucketSeconds int                        `json:"bucket_seconds"`
	From          time.Time                  `json:"from"`
	To            time.Time                  `json:"to"`
	Buckets       []store.AvailabilityBucket `json:"buckets"`
}

func publicCheckSummary(row store.Monitor) CheckSummary {
	return CheckSummary{
		Revision: row.Revision, Status: row.CheckStatus, LastCheckedAt: row.LastCheckedAt,
		HTTPStatus: row.LastHTTPStatus, CheckError: row.LastCheckError,
	}
}

func availabilityWindow(period string, now time.Time) store.AvailabilityWindow {
	step, count := time.Minute, 24*60
	if period == "30d" {
		step, count = time.Hour, 30*24
	}
	end := now.UTC().Truncate(step).Add(step)
	return store.AvailabilityWindow{
		BucketSeconds: int(step.Seconds()),
		From:          end.Add(-time.Duration(count) * step),
		To:            end,
	}
}

// Statuses serves the latest observation for each monitor owned by the current account.
//
// @Summary List the current account's monitor statuses
// @Tags monitors
// @Produce json
// @Security BearerAuth
// @Success 200 {array} MonitorStatus
// @Failure 401 {object} httpx.ErrorResponse
// @Failure 403 {object} httpx.ErrorResponse
// @Failure 429 {object} httpx.ErrorResponse
// @Failure 500 {object} httpx.ErrorResponse
// @Router /api/monitors/status [get]
func (h *Handler) Statuses(w http.ResponseWriter, r *http.Request) {
	rows, err := h.service.Store.MonitorStatuses(r.Context(), httpx.UserID(r.Context()), MaxMonitorsPerUser)
	if err != nil {
		h.fail(w, err)
		return
	}
	statuses := make([]MonitorStatus, 0, len(rows))
	for _, row := range rows {
		statuses = append(statuses, MonitorStatus{ID: row.ID, CheckSummary: publicCheckSummary(row)})
	}
	httpx.WriteJSON(w, http.StatusOK, statuses)
}

// Availability serves the saved observations for a monitor owned by the current account.
//
// @Summary Get monitor availability history
// @Description Returns up to 1440 minute buckets for 24h or 720 hour buckets for 30d. Empty buckets are omitted.
// @Tags monitors
// @Produce json
// @Security BearerAuth
// @Param id path int64 true "Positive monitor ID" minimum(1)
// @Param period query string false "History window" Enums(24h,30d) default(24h)
// @Success 200 {object} Availability
// @Failure 400 {object} httpx.ErrorResponse
// @Failure 401 {object} httpx.ErrorResponse
// @Failure 403 {object} httpx.ErrorResponse
// @Failure 404 {object} httpx.ErrorResponse
// @Failure 429 {object} httpx.ErrorResponse
// @Failure 500 {object} httpx.ErrorResponse
// @Router /api/monitors/{id}/availability [get]
func (h *Handler) Availability(w http.ResponseWriter, r *http.Request) {
	id := monitorID(w, r)
	if id == 0 {
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	period := query.Get("period")
	if len(query) == 0 {
		period = "24h"
	}
	validPeriod := period == "24h" || period == "30d"
	validQuery := len(query) == 0 || (len(query) == 1 && len(query["period"]) == 1)
	if err != nil || !validPeriod || !validQuery {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_period", "Use 24h or 30d as the period")
		return
	}
	window := availabilityWindow(period, time.Now())
	revision, buckets, err := h.service.Store.MonitorAvailability(
		r.Context(),
		httpx.UserID(r.Context()),
		id,
		window,
	)
	if err != nil {
		h.fail(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, Availability{
		Revision: revision, BucketSeconds: window.BucketSeconds, From: window.From, To: window.To, Buckets: buckets,
	})
}
