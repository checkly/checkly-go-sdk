package checkly_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/checkly/checkly-go-sdk/v2"
)

func validateHeartbeatMonitorEmptyPayload(t *testing.T, body []byte) {
	assertRawBodyField(t, body, "tags", `[]`)
	assertRawBodyField(t, body, "alertChannelSubscriptions", `[]`)
	assertRawBodyPath(t, body, `0`, "alertSettings", "reminders", "amount")
	assertRawBodyPath(t, body, `false`, "alertSettings", "parallelRunFailureThreshold", "enabled")
}

func TestCreateHeartbeatMonitorSerializesEmptyValues(t *testing.T) {
	t.Parallel()
	ts := cannedResponseServer(t,
		http.MethodPost,
		"/v1/checks/heartbeat?autoAssignAlerts=false",
		validateHeartbeatMonitorEmptyPayload,
		http.StatusCreated,
		"CreateHeartbeatMonitor.json",
	)
	defer ts.Close()
	client := newTestClient(t, checkly.WithBaseURL(ts.URL), checkly.WithAuth("dummy-key", testAccountID), checkly.WithHTTPClient(ts.Client()))
	_, err := client.CreateHeartbeatMonitor(context.Background(), checkly.HeartbeatMonitor{
		Name: "Heartbeat Monitor #1",
		Heartbeat: checkly.Heartbeat{
			Period:     5,
			PeriodUnit: "days",
			Grace:      0,
			GraceUnit:  "seconds",
		},
	})
	if err != nil {
		t.Error(err)
	}
}

func TestUpdateHeartbeatMonitorSerializesEmptyValues(t *testing.T) {
	t.Parallel()
	ts := cannedResponseServer(t,
		http.MethodPut,
		"/v1/checks/heartbeat/850cd536-a63b-4d33-9a12-8b125718f4e2?autoAssignAlerts=false",
		validateHeartbeatMonitorEmptyPayload,
		http.StatusOK,
		"CreateHeartbeatMonitor.json",
	)
	defer ts.Close()
	client := newTestClient(t, checkly.WithBaseURL(ts.URL), checkly.WithAuth("dummy-key", testAccountID), checkly.WithHTTPClient(ts.Client()))
	_, err := client.UpdateHeartbeatMonitor(
		context.Background(),
		"850cd536-a63b-4d33-9a12-8b125718f4e2",
		checkly.HeartbeatMonitor{
			Name: "Heartbeat Monitor #1",
			Heartbeat: checkly.Heartbeat{
				Period:     5,
				PeriodUnit: "days",
				Grace:      0,
				GraceUnit:  "seconds",
			},
		},
	)
	if err != nil {
		t.Error(err)
	}
}

// A cron monitor sends no period, and a period monitor sends no expression or
// time zone.
func TestHeartbeatMonitorCronSchedule(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	cronMonitor := `{"id":"hb-1","checkType":"HEARTBEAT","name":"TEST","heartbeat":{"expression":"0 15 * * 1-5","timezone":"Europe/Berlin","grace":30,"graceUnit":"minutes","pingToken":"token"}}`
	c, lastBody := newRecordingServer(t, http.StatusCreated, cronMonitor)
	created, err := c.CreateHeartbeatMonitor(ctx, checkly.HeartbeatMonitor{
		Name: "TEST",
		Heartbeat: checkly.Heartbeat{
			Expression: "0 15 * * 1-5",
			Timezone:   "Europe/Berlin",
			Grace:      30,
			GraceUnit:  checkly.HeartbeatUnitMinutes,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertRawBodyPath(t, lastBody(), `"0 15 * * 1-5"`, "heartbeat", "expression")
	assertRawBodyPath(t, lastBody(), `"Europe/Berlin"`, "heartbeat", "timezone")
	assertRawBodyPath(t, lastBody(), `null`, "heartbeat", "period")
	assertRawBodyPath(t, lastBody(), `null`, "heartbeat", "periodUnit")
	assertRawBodyPath(t, lastBody(), `30`, "heartbeat", "grace")

	c, lastBody = newRecordingServer(t, http.StatusOK, cronMonitor)
	created.Heartbeat = checkly.Heartbeat{Period: 1, PeriodUnit: checkly.HeartbeatUnitDays, Grace: 1, GraceUnit: checkly.HeartbeatUnitHours}
	if _, err := c.UpdateHeartbeatMonitor(ctx, "hb-1", *created); err != nil {
		t.Fatal(err)
	}
	assertRawBodyPath(t, lastBody(), `1`, "heartbeat", "period")
	assertRawBodyPath(t, lastBody(), `"days"`, "heartbeat", "periodUnit")
	assertRawBodyPath(t, lastBody(), `null`, "heartbeat", "expression")
	assertRawBodyPath(t, lastBody(), `null`, "heartbeat", "timezone")
}
