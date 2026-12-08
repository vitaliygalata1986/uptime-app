package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"uptime-app/backend/internal/monitor"
	"uptime-app/backend/internal/store"
)

func TestIntegrationMonitorAvailability(t *testing.T) {
	h := integration(t)
	ctx := t.Context()
	owner, _ := result(t, h.do("POST", "register", credentials("checks@example.com", testPassword), "", ""), 201)
	other, _ := result(t, h.do("POST", "register", credentials("other-checks@example.com", testPassword), "", ""), 201)
	// Recreate the prior schema so the migration runs against an existing monitor.
	migrationSQL := []string{
		"DROP TABLE monitor_availability; DROP INDEX monitors_next_check_idx",
		`ALTER TABLE monitors DROP COLUMN revision, DROP COLUMN check_status, DROP COLUMN next_check_at,
		 DROP COLUMN lease_id, DROP COLUMN lease_until, DROP COLUMN last_checked_at,
		 DROP COLUMN last_http_status, DROP COLUMN last_check_error`,
		"DELETE FROM goose_db_version WHERE version_id = 6",
	}
	for _, statement := range migrationSQL {
		if _, err := h.db.SQL.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	var id uint64
	if err := h.db.SQL.QueryRow(`INSERT INTO monitors (user_id, url, interval_seconds, created_at)
		VALUES ($1, 'https://example.com', 60, now()) RETURNING id`, owner.User.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := h.db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	checkStatuses := func(state string) {
		t.Helper()
		w := h.monitorRequest(http.MethodGet, monitorStatusRoute, "", owner.AccessToken)
		expect(t, w, 200)
		var statuses []monitor.MonitorStatus
		if err := json.Unmarshal(w.Body.Bytes(), &statuses); err != nil {
			t.Fatal(err)
		}
		if len(statuses) != 1 || statuses[0].ID != id || statuses[0].Status != state {
			t.Fatalf("expected %s, statuses: %s", state, w.Body)
		}
	}
	checkStatuses("inactive")
	if jobs, err := h.db.ClaimMonitorChecks(ctx, 1); err != nil || len(jobs) != 0 {
		t.Fatalf("inactive monitor was scheduled: %v, %v", jobs, err)
	}

	itemPath := fmt.Sprintf("/api/monitors/%d", id)
	historyPath := itemPath + "/availability"
	expect(t, h.monitorRequest(http.MethodGet, historyPath, "", ""), 401)
	expect(t, h.monitorRequest(http.MethodGet, historyPath, "", other.AccessToken), 404)
	expect(t, h.monitorRequest(http.MethodGet, historyPath+"?period=invalid", "", owner.AccessToken), 400)
	w := h.monitorRequest(http.MethodGet, monitorStatusRoute, "", other.AccessToken)
	expect(t, w, 200)
	if w.Body.String() != "[]\n" {
		t.Fatalf("foreign statuses: %s", w.Body)
	}

	expect(t, h.monitorRequest(http.MethodPatch, itemPath, `{"interval_seconds":60}`, owner.AccessToken), 200)
	checkStatuses("pending")

	claimed := make(chan store.MonitorCheckJob, 2)
	var workers sync.WaitGroup
	for range 2 {
		workers.Go(func() {
			jobs, err := h.db.ClaimMonitorChecks(ctx, 1)
			if err != nil {
				t.Error(err)
			}
			for _, job := range jobs {
				claimed <- job
			}
		})
	}
	workers.Wait()
	close(claimed)
	if len(claimed) != 1 {
		t.Fatalf("claims for the same monitor: %d", len(claimed))
	}
	expiredJob := <-claimed
	if _, err := h.db.SQL.Exec("UPDATE monitors SET lease_until = now() - interval '1 second' WHERE id = $1", id); err != nil {
		t.Fatal(err)
	}

	claim := func() store.MonitorCheckJob {
		t.Helper()
		jobs, err := h.db.ClaimMonitorChecks(ctx, 1)
		if err != nil || len(jobs) != 1 || jobs[0].ID != id {
			t.Fatalf("claim: %v, %v", jobs, err)
		}
		return jobs[0]
	}
	now := time.Now().UTC()
	current := claim()
	if current.LeaseID == expiredJob.LeaseID {
		t.Fatal("lease reused on recovery")
	}
	statusOK, statusError := 200, 500
	complete := func(job store.MonitorCheckJob, status string, code *int) {
		t.Helper()
		err := h.db.CompleteMonitorCheck(ctx, job, store.MonitorCheckResult{
			Status: status, HTTPStatus: code, StartedAt: now,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	complete(expiredJob, "down", &statusError)
	complete(current, "up", &statusOK)
	complete(current, "up", &statusOK)
	checkStatuses("up")
	expect(t, h.monitorRequest(http.MethodPatch, itemPath, `{"interval_seconds":120}`, owner.AccessToken), 200)
	complete(claim(), "down", &statusError)
	checkStatuses("down")

	for _, period := range []string{"24h", "30d"} {
		w := h.monitorRequest(http.MethodGet, historyPath+"?period="+period, "", owner.AccessToken)
		expect(t, w, 200)
		var history monitor.Availability
		if err := json.Unmarshal(w.Body.Bytes(), &history); err != nil {
			t.Fatal(err)
		}
		if len(history.Buckets) != 1 || history.Buckets[0].Successful != 1 || history.Buckets[0].Failed != 1 {
			t.Fatalf("incorrect %s aggregate: %s", period, w.Body)
		}
	}
	window := store.AvailabilityWindow{From: now.Add(time.Minute), BucketSeconds: 60}
	if n, err := h.db.DeleteExpiredAvailability(ctx, window); n != 1 || err != nil {
		t.Fatalf("retention did not remove the expired minute: %d, %v", n, err)
	}

	expect(t, h.monitorRequest(http.MethodPatch, itemPath, `{"interval_seconds":60}`, owner.AccessToken), 200)
	old := claim()
	expect(t, h.monitorRequest(http.MethodPatch, itemPath, `{"url":"https://example.org"}`, owner.AccessToken), 200)
	complete(old, "up", &statusOK)
	checkStatuses("pending")
	w = h.monitorRequest(http.MethodGet, historyPath+"?period=30d", "", owner.AccessToken)
	expect(t, w, 200)
	var history monitor.Availability
	if err := json.Unmarshal(w.Body.Bytes(), &history); err != nil || len(history.Buckets) != 0 {
		t.Fatalf("previous URL history leaked: %s, %v", w.Body, err)
	}
	inFlight := claim()
	expect(t, h.monitorRequest(http.MethodDelete, itemPath, "", owner.AccessToken), 204)
	complete(inFlight, "up", &statusOK)
	expect(t, h.monitorRequest(http.MethodGet, historyPath, "", owner.AccessToken), 404)
}
