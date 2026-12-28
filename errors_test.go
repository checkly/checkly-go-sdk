package checkly_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/checkly/checkly-go-sdk/v2"
)

func TestAPIError(t *testing.T) {
	t.Parallel()
	ts := cannedResponseServer(t,
		http.MethodPost,
		"/v1/checks/api?autoAssignAlerts=false",
		validateAnything,
		http.StatusBadRequest,
		"BadRequest.json",
	)
	defer ts.Close()
	client := newTestClient(t, checkly.WithBaseURL(ts.URL), checkly.WithAuth("dummy-key", testAccountID), checkly.WithHTTPClient(ts.Client()))
	_, err := client.CreateAPICheck(context.Background(), checkly.APICheck{})
	if err == nil {
		t.Error("want error when API returns 'bad request' status, got nil")
	}
	if !strings.Contains(err.Error(), "frequency") {
		t.Errorf("want API error value to contain 'frequency', got %q", err.Error())
	}
}

// errorReply is a canned response for the error tests.
type errorReply struct {
	status int
	header http.Header
	body   string
}

// newErrorServer answers every request with reply and returns a client for
// it, configured further by opts. The client is set up to skip the waits
// between rate-limit retries.
func newErrorServer(t *testing.T, reply errorReply, opts ...checkly.ClientOption) checkly.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		for k, v := range reply.header {
			w.Header()[k] = v
		}
		w.WriteHeader(reply.status)
		_, _ = io.WriteString(w, reply.body)
	}))
	t.Cleanup(srv.Close)
	opts = append([]checkly.ClientOption{checkly.WithBaseURL(srv.URL), checkly.WithAuth("test-key", testAccountID), checkly.WithHTTPClient(srv.Client()), checkly.WithoutRetryWaits()}, opts...)
	return newTestClient(t, opts...)
}

func readFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("fixtures/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestErrorMessages(t *testing.T) {
	t.Parallel()
	html := "<html>\n<head><title>502 Bad Gateway</title></head>\n<body>\n" +
		strings.Repeat("<center>nginx</center>\n", 20) + "</body>\n</html>\n"
	tests := []struct {
		name  string
		reply errorReply
		want  string
		is    []error
		isNot []error
	}{
		{
			name:  "boom 404",
			reply: errorReply{status: 404, body: `{"statusCode":404,"error":"Not Found","message":"Not Found"}`},
			want:  "GET /v1/checks/abc: 404 Not Found",
			is:    []error{checkly.ErrNotFound},
			isNot: []error{checkly.ErrForbidden, checkly.ErrConflict},
		},
		{
			name:  "validation error with keys",
			reply: errorReply{status: 400, body: readFixture(t, "BadRequest.json")},
			want:  `GET /v1/checks/abc: 400 Bad Request: child "frequency" fails because ["frequency" must be one of [5, 10, 15, 30, 60, 720, 1440]] (keys: frequency)`,
			is:    []error{checkly.ErrValidation, checkly.ErrBadRequest},
			isNot: []error{checkly.ErrNotFound},
		},
		{
			name:  "validation error without keys",
			reply: errorReply{status: 400, body: `{"statusCode":400,"error":"Bad Request","message":"Invalid request","validation":{"source":"payload","keys":[]}}`},
			want:  "GET /v1/checks/abc: 400 Bad Request: Invalid request",
			is:    []error{checkly.ErrValidation, checkly.ErrBadRequest},
		},
		{
			name:  "validation block without a keys field",
			reply: errorReply{status: 400, body: `{"statusCode":400,"error":"Bad Request","message":"Invalid request","validation":{"source":"payload"}}`},
			want:  "GET /v1/checks/abc: 400 Bad Request: Invalid request",
			is:    []error{checkly.ErrValidation, checkly.ErrBadRequest},
		},
		{
			name:  "null validation block",
			reply: errorReply{status: 400, body: `{"statusCode":400,"error":"Bad Request","message":"Invalid request","validation":null}`},
			want:  "GET /v1/checks/abc: 400 Bad Request: Invalid request",
			is:    []error{checkly.ErrBadRequest},
			isNot: []error{checkly.ErrValidation},
		},
		{
			name:  "bad request without a validation block",
			reply: errorReply{status: 400, body: `{"statusCode":400,"error":"Bad Request","message":"The \"to\" date should be after the \"from\" date."}`},
			want:  `GET /v1/checks/abc: 400 Bad Request: The "to" date should be after the "from" date.`,
			is:    []error{checkly.ErrBadRequest},
			isNot: []error{checkly.ErrValidation, checkly.ErrSlackIntegrationNotConnected, checkly.ErrUnresolvableSlackHandles, checkly.ErrUnresolvableSlackDestinations},
		},
		{
			// The Slack App alert channel writes send the code as the
			// message and in a code field.
			name:  "slack integration not connected",
			reply: errorReply{status: 400, body: `{"statusCode":400,"error":"Bad Request","message":"slack_integration_not_connected","code":"slack_integration_not_connected"}`},
			want:  "no Slack workspace is connected to the Checkly account. Connect a Slack workspace in the Checkly web app under Account settings > Integrations, then try again.",
			is:    []error{checkly.ErrSlackIntegrationNotConnected, checkly.ErrBadRequest},
			isNot: []error{checkly.ErrValidation, checkly.ErrUnresolvableSlackHandles, checkly.ErrUnresolvableSlackDestinations},
		},
		{
			name:  "unresolvable slack handles",
			reply: errorReply{status: 400, body: `{"statusCode":400,"error":"Bad Request","message":"unresolvable_handles","code":"unresolvable_handles","details":[{"handle":"@alice","reason":"handle_not_found"},{"handle":"@here","reason":"handle_reserved"}]}`},
			want:  "the connected Slack workspace cannot resolve the Slack handles @alice (no member has it), @here (reserved by Slack). Use the Slack handles of members of the connected Slack workspace.",
			is:    []error{checkly.ErrUnresolvableSlackHandles, checkly.ErrBadRequest},
			isNot: []error{checkly.ErrValidation, checkly.ErrSlackIntegrationNotConnected, checkly.ErrUnresolvableSlackDestinations},
		},
		{
			name:  "unresolvable slack handle with an unknown reason",
			reply: errorReply{status: 400, body: `{"statusCode":400,"error":"Bad Request","message":"unresolvable_handles","code":"unresolvable_handles","details":[{"handle":"@bob","reason":"handle_ambiguous"},{"handle":"@carol","reason":"handle_suspended"}]}`},
			want:  "the connected Slack workspace cannot resolve the Slack handles @bob (several members have it), @carol (handle_suspended). Use the Slack handles of members of the connected Slack workspace.",
			is:    []error{checkly.ErrUnresolvableSlackHandles, checkly.ErrBadRequest},
		},
		{
			name:  "unresolvable slack handles with details of another shape",
			reply: errorReply{status: 400, body: `{"statusCode":400,"error":"Bad Request","message":"unresolvable_handles","code":"unresolvable_handles","details":["@alice"]}`},
			want:  "the connected Slack workspace cannot resolve some of the Slack handles. Use the Slack handles of members of the connected Slack workspace.",
			is:    []error{checkly.ErrUnresolvableSlackHandles, checkly.ErrBadRequest},
		},
		{
			name:  "slack integration not connected in errorCode",
			reply: errorReply{status: 400, body: `{"statusCode":400,"error":"Bad Request","message":"Connect a Slack workspace first.","errorCode":"ERR_SLACK_INTEGRATION_NOT_CONNECTED"}`},
			want:  "no Slack workspace is connected to the Checkly account. Connect a Slack workspace in the Checkly web app under Account settings > Integrations, then try again.",
			is:    []error{checkly.ErrSlackIntegrationNotConnected, checkly.ErrBadRequest},
			isNot: []error{checkly.ErrValidation, checkly.ErrUnresolvableSlackHandles, checkly.ErrUnresolvableSlackDestinations},
		},
		{
			name:  "unresolvable slack handle in errorCode",
			reply: errorReply{status: 400, body: `{"statusCode":400,"error":"Bad Request","message":"Some Slack handles could not be resolved.","errorCode":"ERR_UNRESOLVABLE_SLACK_HANDLE","details":[{"handle":"@alice","reason":"handle_not_found"}]}`},
			want:  "the connected Slack workspace cannot resolve the Slack handles @alice (no member has it). Use the Slack handles of members of the connected Slack workspace.",
			is:    []error{checkly.ErrUnresolvableSlackHandles, checkly.ErrBadRequest},
			isNot: []error{checkly.ErrValidation, checkly.ErrSlackIntegrationNotConnected, checkly.ErrUnresolvableSlackDestinations},
		},
		{
			// The public alert channel writes report #channels and
			// @handles under one code, with a readable message.
			name:  "unresolvable slack destinations",
			reply: errorReply{status: 400, body: `{"statusCode":400,"error":"Bad Request","message":"Some Slack destinations can't be used: #gone is not in the connected Slack workspace; @alice matches no member of the connected Slack workspace.","errorCode":"ERR_UNRESOLVABLE_SLACK_DESTINATIONS","details":[{"entry":"#gone","reason":"channel_not_found"},{"entry":"@alice","reason":"handle_not_found"}]}`},
			want:  "the connected Slack workspace cannot resolve the Slack channels and handles #gone (not in the workspace; it may be archived, or private without the Checkly app invited), @alice (no member has it). Use channels and the handles of members of the connected Slack workspace, and invite the Checkly app to private channels.",
			is:    []error{checkly.ErrUnresolvableSlackDestinations, checkly.ErrBadRequest},
			isNot: []error{checkly.ErrValidation, checkly.ErrSlackIntegrationNotConnected, checkly.ErrUnresolvableSlackHandles},
		},
		{
			name:  "unresolvable slack destinations with an unknown reason",
			reply: errorReply{status: 400, body: `{"statusCode":400,"error":"Bad Request","message":"Some Slack destinations can't be used.","errorCode":"ERR_UNRESOLVABLE_SLACK_DESTINATIONS","details":[{"entry":"@here","reason":"handle_reserved"},{"entry":"#x","reason":"channel_frozen"}]}`},
			want:  "the connected Slack workspace cannot resolve the Slack channels and handles @here (reserved by Slack), #x (channel_frozen). Use channels and the handles of members of the connected Slack workspace, and invite the Checkly app to private channels.",
			is:    []error{checkly.ErrUnresolvableSlackDestinations, checkly.ErrBadRequest},
		},
		{
			name:  "unresolvable slack destinations with details of another shape",
			reply: errorReply{status: 400, body: `{"statusCode":400,"error":"Bad Request","message":"Some Slack destinations can't be used.","errorCode":"ERR_UNRESOLVABLE_SLACK_DESTINATIONS","details":{"entry":"#gone"}}`},
			want:  "the connected Slack workspace cannot resolve some of the Slack channels and handles. Use channels and the handles of members of the connected Slack workspace, and invite the Checkly app to private channels.",
			is:    []error{checkly.ErrUnresolvableSlackDestinations, checkly.ErrBadRequest},
		},
		{
			// A code without a sentinel is still shown, once.
			name:  "slack app missing account context",
			reply: errorReply{status: 400, body: `{"statusCode":400,"error":"Bad Request","message":"slack_app_missing_account_context","code":"slack_app_missing_account_context"}`},
			want:  "GET /v1/checks/abc: 400 Bad Request [slack_app_missing_account_context]",
			is:    []error{checkly.ErrBadRequest},
			isNot: []error{checkly.ErrSlackIntegrationNotConnected, checkly.ErrUnresolvableSlackHandles, checkly.ErrUnresolvableSlackDestinations},
		},
		{
			name:  "error code takes precedence over code",
			reply: errorReply{status: 400, body: `{"statusCode":400,"error":"Bad Request","message":"Not allowed.","errorCode":"ERR_SOMETHING_ELSE","code":"slack_integration_not_connected"}`},
			want:  "GET /v1/checks/abc: 400 Bad Request [ERR_SOMETHING_ELSE]: Not allowed.",
			is:    []error{checkly.ErrBadRequest},
			isNot: []error{checkly.ErrSlackIntegrationNotConnected},
		},
		{
			// A code that is not a string is left out, and the rest of
			// the body is still read.
			name:  "code that is not a string",
			reply: errorReply{status: 400, body: `{"statusCode":400,"error":"Bad Request","message":"Invalid request","code":42}`},
			want:  "GET /v1/checks/abc: 400 Bad Request: Invalid request",
			is:    []error{checkly.ErrBadRequest},
		},
		{
			name:  "bad token",
			reply: errorReply{status: 401, body: `{"statusCode":401,"error":"Unauthorized","message":"Bad token"}`},
			want:  "GET /v1/checks/abc: 401 Unauthorized: Bad token. Check the API key.",
			is:    []error{checkly.ErrUnauthorized},
		},
		{
			name:  "plan limit",
			reply: errorReply{status: 402, body: `{"statusCode":402,"error":"Payment Required","message":"You have reached the maximum number of API checks on your plan."}`},
			want:  "GET /v1/checks/abc: 402 Payment Required: You have reached the maximum number of API checks on your plan.",
			is:    []error{checkly.ErrPlanLimit},
		},
		{
			// Every refusal for an inaccessible account also carries the
			// refused-by header; the error code decides the hint.
			name: "account not accessible",
			reply: errorReply{
				status: 403,
				header: http.Header{"X-Checkly-Refused-By": {"permission"}},
				body:   `{"statusCode":403,"error":"Forbidden","message":"The selected account is not accessible with the provided credentials.","errorCode":"ERR_ACCOUNT_NOT_ACCESSIBLE"}`,
			},
			want:  `GET /v1/checks/abc: 403 Forbidden [ERR_ACCOUNT_NOT_ACCESSIBLE]: The selected account is not accessible with the provided credentials. Check the account ID "` + testAccountID + `".`,
			is:    []error{checkly.ErrAccountNotAccessible, checkly.ErrForbidden},
			isNot: []error{checkly.ErrUnauthorized},
		},
		{
			name: "refused by role",
			reply: errorReply{
				status: 403,
				header: http.Header{"X-Checkly-Refused-By": {"permission"}},
				body:   `{"statusCode":403,"error":"Forbidden","message":"Forbidden"}`,
			},
			want:  "GET /v1/checks/abc: 403 Forbidden. The API key's role does not permit this action.",
			is:    []error{checkly.ErrForbidden},
			isNot: []error{checkly.ErrAccountNotAccessible},
		},
		{
			// Only ERR_ACCOUNT_NOT_ACCESSIBLE gets a hint; another error
			// code still suppresses the role hint of the refused-by header.
			name: "refused with another error code",
			reply: errorReply{
				status: 403,
				header: http.Header{"X-Checkly-Refused-By": {"permission"}},
				body:   `{"statusCode":403,"error":"Forbidden","message":"Not allowed.","errorCode":"ERR_SOMETHING_ELSE"}`,
			},
			want:  "GET /v1/checks/abc: 403 Forbidden [ERR_SOMETHING_ELSE]: Not allowed.",
			is:    []error{checkly.ErrForbidden},
			isNot: []error{checkly.ErrAccountNotAccessible},
		},
		{
			name:  "forbidden without a hint",
			reply: errorReply{status: 403, body: `{"statusCode":403,"error":"Forbidden","message":"Your account is blocked."}`},
			want:  "GET /v1/checks/abc: 403 Forbidden: Your account is blocked.",
			is:    []error{checkly.ErrForbidden},
		},
		{
			name:  "conflict",
			reply: errorReply{status: 409, body: `{"statusCode":409,"error":"Conflict","message":"The environment variable already exists"}`},
			want:  "GET /v1/checks/abc: 409 Conflict: The environment variable already exists",
			is:    []error{checkly.ErrConflict},
		},
		{
			name: "rate limited after the retries",
			reply: errorReply{
				status: 429,
				header: http.Header{"Retry-After": {"12"}},
				body:   `{"statusCode":429,"error":"Too Many Requests","message":"Rate limit exceeded"}`,
			},
			want: "GET /v1/checks/abc: 429 Too Many Requests: Rate limit exceeded (retried 4 times; retry after 12s)",
			is:   []error{checkly.ErrRateLimited},
		},
		{
			// The client caps its own waits, but reports the server's hint
			// as it is.
			name: "rate limited with a long hint",
			reply: errorReply{
				status: 429,
				header: http.Header{"Retry-After": {"120"}},
				body:   `{"statusCode":429,"error":"Too Many Requests","message":"Rate limit exceeded"}`,
			},
			want: "GET /v1/checks/abc: 429 Too Many Requests: Rate limit exceeded (retried 4 times; retry after 2m0s)",
			is:   []error{checkly.ErrRateLimited},
		},
		{
			name:  "boom 500",
			reply: errorReply{status: 500, body: `{"statusCode":500,"error":"Internal Server Error","message":"An internal server error occurred"}`},
			want:  "GET /v1/checks/abc: 500 Internal Server Error: An internal server error occurred",
			isNot: []error{checkly.ErrNotFound, checkly.ErrForbidden, checkly.ErrRateLimited},
		},
		{
			name:  "html from a proxy is collapsed and truncated",
			reply: errorReply{status: 502, header: http.Header{"Content-Type": {"text/html"}}, body: html},
			want: "GET /v1/checks/abc: 502 Bad Gateway: " +
				(`<html> <head><title>502 Bad Gateway</title></head> <body> ` + strings.Repeat("<center>nginx</center> ", 20))[:500] +
				"… (truncated)",
		},
		{
			// A JSON message is collapsed and truncated like a body that is
			// not JSON, without splitting the multi-byte "é" at the cut.
			name:  "long json message",
			reply: errorReply{status: 400, body: `{"statusCode":400,"error":"Bad Request","message":"` + strings.Repeat("x", 499) + `é tail\n\n  more"}`},
			want:  "GET /v1/checks/abc: 400 Bad Request: " + strings.Repeat("x", 499) + "… (truncated)",
		},
		{
			name:  "json message whitespace",
			reply: errorReply{status: 402, body: `{"statusCode":402,"error":"Payment Required","message":"[a] over the limit\n[b]  over the limit"}`},
			want:  "GET /v1/checks/abc: 402 Payment Required: [a] over the limit [b] over the limit",
			is:    []error{checkly.ErrPlanLimit},
		},
		{
			name:  "plain text",
			reply: errorReply{status: 413, header: http.Header{"Content-Type": {"text/plain"}}, body: "Payload content length\n  greater than maximum allowed\n"},
			want:  "GET /v1/checks/abc: 413 Request Entity Too Large: Payload content length greater than maximum allowed",
		},
		{
			name:  "json with a reason but no message",
			reply: errorReply{status: 418, body: `{"statusCode":418,"error":"Short And Stout"}`},
			want:  "GET /v1/checks/abc: 418 Short And Stout",
		},
		{
			name:  "empty body",
			reply: errorReply{status: 404},
			want:  "GET /v1/checks/abc: 404 Not Found",
			is:    []error{checkly.ErrNotFound},
		},
		{
			name:  "unexpected success status",
			reply: errorReply{status: 201, body: `{"name":"SECRET-RESPONSE-MARKER"}`},
			want:  "GET /v1/checks/abc: unexpected 201 Created response, want 200 OK",
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newErrorServer(t, tt.reply)
			_, err := c.GetCheck(context.Background(), "abc")
			if err == nil {
				t.Fatal("want error, got nil")
			}
			if err.Error() != tt.want {
				t.Errorf("want error\n%q\ngot\n%q", tt.want, err.Error())
			}
			var apiErr *checkly.APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != tt.reply.status {
				t.Fatalf("want *APIError with status %d, got %#v", tt.reply.status, err)
			}
			// A success body is a resource, which may hold secrets, not an
			// error message.
			if tt.reply.status < 300 && apiErr.Message != "" {
				t.Errorf("want no Message for a success status, got %q", apiErr.Message)
			}
			// The sentinels also match through wrapping.
			wrapped := fmt.Errorf("reading check: %w", err)
			for _, target := range tt.is {
				if !errors.Is(wrapped, target) {
					t.Errorf("want errors.Is(err, %v)", target)
				}
			}
			for _, target := range tt.isNot {
				if errors.Is(wrapped, target) {
					t.Errorf("want !errors.Is(err, %v)", target)
				}
			}
			if got, want := checkly.IsNotFound(wrapped), tt.reply.status == 404; got != want {
				t.Errorf("want IsNotFound %v, got %v", want, got)
			}
		})
	}
}

func TestAPIErrorFields(t *testing.T) {
	t.Parallel()
	c := newErrorServer(t, errorReply{
		status: 429,
		header: http.Header{"Retry-After": {"12"}},
		body:   `{"statusCode":429,"error":"Too Many Requests","message":"Rate limit exceeded"}`,
	})
	_, err := c.GetCheck(context.Background(), "abc?x=1")
	var apiErr *checkly.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("want *APIError, got %v", err)
	}
	if apiErr.Method != "GET" || apiErr.Path != "/v1/checks/abc" || apiErr.Message != "Rate limit exceeded" || apiErr.RetryAfter != 12*time.Second {
		t.Errorf("unexpected fields %#v", apiErr)
	}
}

// TestAPIErrorPlanLimits checks that a 402 names the plan rules that refused
// the request without changing the error text, and that a body without them,
// or with another shape, still gives the message.
func TestAPIErrorPlanLimits(t *testing.T) {
	t.Parallel()
	const message = `"statusCode":402,"error":"Payment Required","message":"Not on your plan."`
	tests := []struct {
		name string
		body string
		want []checkly.PlanLimit
	}{
		{
			name: "location rule",
			body: `{` + message + `,"validationErrors":[{"name":"Home","rule":"run-location","reason":"Not on your plan.","deniedLocations":["eu-west-1"],"allowedLocations":["eu-central-1","us-east-1"],"maxLocations":3}]}`,
			want: []checkly.PlanLimit{{
				Rule:             checkly.PlanRuleRunLocation,
				Reason:           "Not on your plan.",
				DeniedLocations:  []string{"eu-west-1"},
				AllowedLocations: []string{"eu-central-1", "us-east-1"},
				MaxLocations:     3,
			}},
		},
		{
			name: "rule without details",
			body: `{` + message + `,"validationErrors":[{"id":"abc","rule":"uptime-retry-strategy","reason":"Not on your plan."}]}`,
			want: []checkly.PlanLimit{{Rule: checkly.PlanRuleUptimeRetryStrategy, Reason: "Not on your plan."}},
		},
		{name: "no rules", body: `{` + message + `}`},
		{name: "another shape", body: `{` + message + `,"validationErrors":["run-location"]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newErrorServer(t, errorReply{status: 402, body: tt.body})
			_, err := client.GetCheck(context.Background(), "abc")
			var apiErr *checkly.APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("got error %v (%T), want an *APIError", err, err)
			}
			if !reflect.DeepEqual(apiErr.PlanLimits, tt.want) {
				t.Errorf("got PlanLimits %#v, want %#v", apiErr.PlanLimits, tt.want)
			}
			if want := "GET /v1/checks/abc: 402 Payment Required: Not on your plan."; err.Error() != want {
				t.Errorf("got error text %q, want %q", err.Error(), want)
			}
		})
	}
}

// TestSlackIntegrationNotConnectedError checks that a response with either
// name of the code is a SlackIntegrationNotConnectedError, which errors.As
// also finds as its *APIError with the response's details.
func TestSlackIntegrationNotConnectedError(t *testing.T) {
	t.Parallel()
	for _, body := range []string{
		`{"statusCode":400,"error":"Bad Request","message":"slack_integration_not_connected","code":"slack_integration_not_connected"}`,
		`{"statusCode":400,"error":"Bad Request","message":"Connect a Slack workspace first.","errorCode":"ERR_SLACK_INTEGRATION_NOT_CONNECTED"}`,
	} {
		c := newErrorServer(t, errorReply{status: 400, body: body})
		_, err := c.GetCheck(context.Background(), "abc")
		var slackErr *checkly.SlackIntegrationNotConnectedError
		if !errors.As(err, &slackErr) {
			t.Fatalf("want *SlackIntegrationNotConnectedError, got %T: %v", err, err)
		}
		var apiErr *checkly.APIError
		if !errors.As(err, &apiErr) || apiErr != slackErr.APIError {
			t.Fatalf("errors.As does not find the embedded *APIError: %v", err)
		}
		if apiErr.Method != "GET" || apiErr.Path != "/v1/checks/abc" || apiErr.StatusCode != 400 {
			t.Errorf("unexpected fields %#v", apiErr)
		}
		// The embedded error keeps the full text for callers that log it.
		if got := apiErr.Error(); !strings.HasPrefix(got, "GET /v1/checks/abc: 400 Bad Request [") {
			t.Errorf("APIError text = %q", got)
		}
	}
	// A 400 with another code is a plain *APIError.
	c := newErrorServer(t, errorReply{status: 400, body: `{"statusCode":400,"error":"Bad Request","message":"Invalid"}`})
	_, err := c.GetCheck(context.Background(), "abc")
	var slackErr *checkly.SlackIntegrationNotConnectedError
	if errors.As(err, &slackErr) {
		t.Errorf("a 400 without the code is a SlackIntegrationNotConnectedError: %v", err)
	}
}

// TestUnresolvableSlackHandlesError checks that a response with either name
// of the unresolvable Slack handle code is an UnresolvableSlackHandlesError
// with the handles, which errors.As also finds as its *APIError, and that no
// other response is one.
func TestUnresolvableSlackHandlesError(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		body     string
		wantType bool
		want     []checkly.UnresolvedSlackHandle
	}{
		{
			name:     "unresolvable handles",
			body:     `{"statusCode":400,"error":"Bad Request","message":"unresolvable_handles","code":"unresolvable_handles","details":[{"handle":"@alice","reason":"handle_not_found"},{"handle":"@bob","reason":"handle_ambiguous"}]}`,
			wantType: true,
			want:     []checkly.UnresolvedSlackHandle{{Handle: "@alice", Reason: "handle_not_found"}, {Handle: "@bob", Reason: "handle_ambiguous"}},
		},
		{
			name:     "unresolvable slack handle in errorCode",
			body:     `{"statusCode":400,"error":"Bad Request","message":"Some Slack handles could not be resolved.","errorCode":"ERR_UNRESOLVABLE_SLACK_HANDLE","details":[{"handle":"@here","reason":"handle_reserved"}]}`,
			wantType: true,
			want:     []checkly.UnresolvedSlackHandle{{Handle: "@here", Reason: "handle_reserved"}},
		},
		{
			name:     "unresolvable handles with details of another shape",
			body:     `{"statusCode":400,"error":"Bad Request","message":"unresolvable_handles","code":"unresolvable_handles","details":["@alice"]}`,
			wantType: true,
		},
		{
			name: "details with another code",
			body: `{"statusCode":400,"error":"Bad Request","message":"Invalid","code":"something_else","details":[{"handle":"@alice","reason":"handle_not_found"}]}`,
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := newErrorServer(t, errorReply{status: 400, body: tc.body})
			_, err := c.GetCheck(context.Background(), "abc")
			var apiErr *checkly.APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != 400 {
				t.Fatalf("want a 400 *APIError, got %v", err)
			}
			var slackErr *checkly.UnresolvableSlackHandlesError
			if got := errors.As(err, &slackErr); got != tc.wantType {
				t.Fatalf("errors.As UnresolvableSlackHandlesError = %v, want %v (%v)", got, tc.wantType, err)
			}
			if !tc.wantType {
				return
			}
			if slackErr.APIError != apiErr {
				t.Errorf("embedded APIError %p is not the one errors.As finds, %p", slackErr.APIError, apiErr)
			}
			if !reflect.DeepEqual(slackErr.Handles, tc.want) {
				t.Errorf("Handles = %#v, want %#v", slackErr.Handles, tc.want)
			}
			if !errors.Is(err, checkly.ErrUnresolvableSlackHandles) || !errors.Is(err, checkly.ErrBadRequest) {
				t.Errorf("want a match for ErrUnresolvableSlackHandles and ErrBadRequest: %v", err)
			}
		})
	}
}

// TestUnresolvableSlackDestinationsError checks that a response with the
// unresolvable Slack destinations code is an
// UnresolvableSlackDestinationsError with the channels and handles, which
// errors.As also finds as its *APIError, and that it is not an
// UnresolvableSlackHandlesError.
func TestUnresolvableSlackDestinationsError(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		body string
		want []checkly.UnresolvedSlackDestination
	}{
		{
			name: "channels and handles",
			body: `{"statusCode":400,"error":"Bad Request","message":"Some Slack destinations can't be used.","errorCode":"ERR_UNRESOLVABLE_SLACK_DESTINATIONS","details":[{"entry":"#gone","reason":"channel_not_found"},{"entry":"@bob","reason":"handle_ambiguous"}]}`,
			want: []checkly.UnresolvedSlackDestination{{Entry: "#gone", Reason: "channel_not_found"}, {Entry: "@bob", Reason: "handle_ambiguous"}},
		},
		{
			name: "details of another shape",
			body: `{"statusCode":400,"error":"Bad Request","message":"Some Slack destinations can't be used.","errorCode":"ERR_UNRESOLVABLE_SLACK_DESTINATIONS","details":"#gone"}`,
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := newErrorServer(t, errorReply{status: 400, body: tc.body})
			_, err := c.GetCheck(context.Background(), "abc")
			var slackErr *checkly.UnresolvableSlackDestinationsError
			if !errors.As(err, &slackErr) {
				t.Fatalf("want *UnresolvableSlackDestinationsError, got %T: %v", err, err)
			}
			var apiErr *checkly.APIError
			if !errors.As(err, &apiErr) || apiErr != slackErr.APIError {
				t.Fatalf("errors.As does not find the embedded *APIError: %v", err)
			}
			if apiErr.StatusCode != 400 || apiErr.Code != "ERR_UNRESOLVABLE_SLACK_DESTINATIONS" || apiErr.Message != "Some Slack destinations can't be used." {
				t.Errorf("unexpected fields %#v", apiErr)
			}
			if !reflect.DeepEqual(slackErr.Destinations, tc.want) {
				t.Errorf("Destinations = %#v, want %#v", slackErr.Destinations, tc.want)
			}
			var handlesErr *checkly.UnresolvableSlackHandlesError
			if errors.As(err, &handlesErr) || errors.Is(err, checkly.ErrUnresolvableSlackHandles) {
				t.Errorf("want no UnresolvableSlackHandlesError match: %v", err)
			}
		})
	}
}

// TestAPIErrorLiteral checks that an APIError built by a caller, as in tests
// that fake the client, renders and classifies sensibly.
func TestAPIErrorLiteral(t *testing.T) {
	t.Parallel()
	err := &checkly.APIError{StatusCode: 404}
	if got, want := err.Error(), "404 Not Found"; got != want {
		t.Errorf("want %q, got %q", want, got)
	}
	if !checkly.IsNotFound(fmt.Errorf("x: %w", err)) {
		t.Error("want IsNotFound")
	}
	if checkly.IsNotFound(&checkly.APIError{StatusCode: 400, Message: "check 404 not found"}) {
		t.Error("want a 400 not to match IsNotFound, whatever its message")
	}
	if checkly.IsNotFound(errors.New("GET /v1/checks/404: 500 Internal Server Error")) {
		t.Error("want an untyped error not to match IsNotFound")
	}
	if checkly.IsNotFound(nil) {
		t.Error("want nil not to match IsNotFound")
	}
	if !errors.Is(&checkly.APIError{StatusCode: 400, Details: []string{"name"}}, checkly.ErrValidation) {
		t.Error("want a 400 with Details to match ErrValidation")
	}
	if errors.Is(&checkly.APIError{StatusCode: 409, Details: []string{"name"}}, checkly.ErrValidation) {
		t.Error("want a 409 not to match ErrValidation, whatever its Details")
	}
}

func TestDecodeErrorOmitsBody(t *testing.T) {
	t.Parallel()
	c := newErrorServer(t, errorReply{status: 200, body: `{"checkType":"API","frequency":"SECRET-RESPONSE-MARKER"}`})
	_, err := c.GetCheck(context.Background(), "abc")
	if err == nil {
		t.Fatal("want decode error, got nil")
	}
	msg := err.Error()
	if strings.Contains(msg, "SECRET-RESPONSE-MARKER") {
		t.Errorf("want the response body left out of the error, got %q", msg)
	}
	if want := "GET /v1/checks/abc: decoding 200 response (56 bytes): "; !strings.HasPrefix(msg, want) {
		t.Errorf("want error starting with %q, got %q", want, msg)
	}
	var apiErr *checkly.APIError
	if errors.As(err, &apiErr) {
		t.Errorf("want a decode error not to be an *APIError, got %v", apiErr)
	}
}

// TestRateLimitRetryAfter checks that RetryAfter is the server's uncapped
// hint in each header form, and that the error text rounds it up to whole
// seconds.
func TestRateLimitRetryAfter(t *testing.T) {
	t.Parallel()
	inTwoMinutes := time.Now().Add(2 * time.Minute)
	tests := []struct {
		name     string
		header   http.Header
		min, max time.Duration
		text     string
	}{
		{"retry-after seconds", http.Header{"Retry-After": {"120"}}, 120 * time.Second, 120 * time.Second, "retry after 2m0s"},
		{"retry-after date", http.Header{"Retry-After": {inTwoMinutes.UTC().Format(http.TimeFormat)}}, 110 * time.Second, 120 * time.Second, "retry after "},
		{"reset", http.Header{"X-Ratelimit-Reset": {strconv.FormatInt(inTwoMinutes.Unix(), 10)}}, 110 * time.Second, 120 * time.Second, "retry after "},
		// A reset two seconds ahead leaves a wait of one to two seconds,
		// depending on when the request lands within the current second.
		// Rounding up is covered exactly by TestCeilSeconds.
		{"short reset", http.Header{"X-Ratelimit-Reset": {strconv.FormatInt(time.Now().Unix()+2, 10)}}, time.Nanosecond, 2 * time.Second, "retry after "},
		// A hint centuries ahead saturates at the maximum Duration, which
		// cannot be rounded up to whole seconds without overflowing.
		{"far-future reset", http.Header{"X-Ratelimit-Reset": {"99999999999999"}}, math.MaxInt64, math.MaxInt64, "retry after 2562047h47m16.854775807s)"},
		{"far-future retry-after date", http.Header{"Retry-After": {"Fri, 31 Dec 9999 23:59:59 GMT"}}, math.MaxInt64, math.MaxInt64, "retry after 2562047h47m16.854775807s)"},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newErrorServer(t, errorReply{status: 429, header: tt.header})
			_, err := c.GetCheck(context.Background(), "abc")
			var apiErr *checkly.APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("want *APIError, got %v", err)
			}
			if apiErr.RetryAfter < tt.min || apiErr.RetryAfter > tt.max {
				t.Errorf("want RetryAfter within [%v, %v], got %v", tt.min, tt.max, apiErr.RetryAfter)
			}
			if !strings.Contains(err.Error(), tt.text) || strings.Contains(err.Error(), "retry after 0s") {
				t.Errorf("want error containing %q, got %q", tt.text, err)
			}
		})
	}
}

// TestErrorOmitsSecrets checks that the SDK puts neither the API key nor the
// request payload into an error. When the server itself echoes them in its
// error body, they reach the error only as part of the backend's message. The
// create methods covered are those whose errors used to include the payload.
func TestErrorOmitsSecrets(t *testing.T) {
	t.Parallel()
	const apiKey = "SECRET-API-KEY-MARKER"
	const payload = "SECRET-PAYLOAD-MARKER"
	secrets := []string{apiKey, payload}
	calls := []struct {
		request string
		call    func(context.Context, checkly.Client) error
	}{
		{"POST /v1/checks/api", func(ctx context.Context, c checkly.Client) error {
			_, err := c.CreateAPICheck(ctx, checkly.APICheck{
				Name:    payload,
				Request: checkly.Request{BasicAuth: &checkly.BasicAuth{Username: "user", Password: payload}},
			})
			return err
		}},
		{"POST /v1/alert-channels", func(ctx context.Context, c checkly.Client) error {
			_, err := c.CreateAlertChannel(ctx, checkly.AlertChannel{
				Type:    checkly.AlertChannelTypeWebhook,
				Webhook: &checkly.AlertChannelWebhook{Name: "hook", URL: "https://example.com", WebhookSecret: payload},
			})
			return err
		}},
		{"POST /v1/dashboards", func(ctx context.Context, c checkly.Client) error {
			_, err := c.CreateDashboard(ctx, checkly.Dashboard{Description: payload})
			return err
		}},
		{"POST /v1/maintenance-windows", func(ctx context.Context, c checkly.Client) error {
			_, err := c.CreateMaintenanceWindow(ctx, checkly.MaintenanceWindow{Name: payload})
			return err
		}},
		{"POST /v1/private-locations", func(ctx context.Context, c checkly.Client) error {
			_, err := c.CreatePrivateLocation(ctx, checkly.PrivateLocation{Name: payload})
			return err
		}},
	}
	tests := []struct {
		name string
		// reply builds the error body from the request's Authorization
		// header and body.
		reply func(auth, body string) string
	}{
		{"no echo", func(string, string) string {
			return `{"statusCode":500,"error":"Internal Server Error","message":"An internal server error occurred"}`
		}},
		{"echo as text", func(auth, body string) string {
			return "auth " + auth + " body " + body
		}},
		{"echo in json message", func(auth, body string) string {
			msg, _ := json.Marshal(map[string]any{
				"statusCode": 500,
				"error":      "Internal Server Error",
				"message":    "auth " + auth + " body " + body,
			})
			return string(msg)
		}},
	}
	for _, tt := range tests {
		for _, call := range calls {
			tt, call := tt, call
			t.Run(tt.name+"/"+call.request, func(t *testing.T) {
				t.Parallel()
				sentBodies := make(chan string, 1)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					body, _ := io.ReadAll(r.Body)
					sentBodies <- string(body)
					w.WriteHeader(500)
					_, _ = io.WriteString(w, tt.reply(r.Header.Get("Authorization"), string(body)))
				}))
				t.Cleanup(srv.Close)
				c := newTestClient(t, checkly.WithBaseURL(srv.URL), checkly.WithAuth(apiKey, testAccountID), checkly.WithHTTPClient(srv.Client()))
				err := call.call(context.Background(), c)
				// Guard against a test whose payload lacks the marker.
				if sent := <-sentBodies; !strings.Contains(sent, payload) {
					t.Fatalf("want the request body to contain %s, got %q", payload, sent)
				}
				var apiErr *checkly.APIError
				if !errors.As(err, &apiErr) {
					t.Fatalf("want *APIError, got %v", err)
				}
				// The message is capped, which limits how much of an echoed
				// request it can show.
				if max := 500 + len("… (truncated)"); len(apiErr.Message) > max {
					t.Errorf("want Message of at most %d bytes, got %d", max, len(apiErr.Message))
				}
				// Whatever the server echoed is only in the backend's message;
				// the rest of the error text holds no secret.
				rest := strings.Replace(err.Error(), apiErr.Message, "", 1)
				for _, secret := range secrets {
					if strings.Contains(rest, secret) {
						t.Errorf("want %s only inside the backend message, got %q", secret, err)
					}
				}
				if tt.name == "no echo" {
					want := call.request + ": 500 Internal Server Error: An internal server error occurred"
					if err.Error() != want {
						t.Errorf("want %q, got %q", want, err)
					}
				}
			})
		}
	}
}

func TestTransportErrors(t *testing.T) {
	t.Parallel()
	t.Run("closed server", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.NotFoundHandler())
		host := srv.Listener.Addr().String()
		srv.Close()
		c := newTestClient(t, checkly.WithBaseURL(srv.URL), checkly.WithAuth("test-key", testAccountID))
		err := c.DeleteCheck(context.Background(), "abc")
		want := "DELETE /v1/checks/abc: request to " + host + " failed: "
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Fatalf("want error starting with %q, got %v", want, err)
		}
		var urlErr *url.Error
		if !errors.As(err, &urlErr) {
			t.Errorf("want a *url.Error in the chain, got %v", err)
		}
		var apiErr *checkly.APIError
		if errors.As(err, &apiErr) {
			t.Errorf("want a transport error not to be an *APIError, got %v", apiErr)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.NotFoundHandler())
		t.Cleanup(srv.Close)
		c := newTestClient(t, checkly.WithBaseURL(srv.URL), checkly.WithAuth("test-key", testAccountID), checkly.WithHTTPClient(srv.Client()))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := c.GetCheck(ctx, "abc")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want context.Canceled, got %v", err)
		}
		var urlErr *url.Error
		if !errors.As(err, &urlErr) {
			t.Errorf("want a *url.Error in the chain, got %v", err)
		}
		want := "GET /v1/checks/abc: request to " + srv.Listener.Addr().String() + " failed: context canceled"
		if err.Error() != want {
			t.Errorf("want %q, got %q", want, err)
		}
	})
	t.Run("deadline", func(t *testing.T) {
		t.Parallel()
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}))
		t.Cleanup(srv.Close)
		t.Cleanup(func() { close(release) })
		c := newTestClient(t, checkly.WithBaseURL(srv.URL), checkly.WithAuth("test-key", testAccountID), checkly.WithHTTPClient(srv.Client()))
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, err := c.GetCheck(ctx, "abc?x=1")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("want context.DeadlineExceeded, got %v", err)
		}
		var urlErr *url.Error
		if !errors.As(err, &urlErr) {
			t.Errorf("want a *url.Error in the chain, got %v", err)
		}
		want := "GET /v1/checks/abc: request to " + srv.Listener.Addr().String() + " failed: context deadline exceeded"
		if err.Error() != want {
			t.Errorf("want %q, got %q", want, err)
		}
	})
}

// TestCreateChecksStatusBeforeDecoding checks that the create methods that
// used to decode the body before checking the status report an error body
// that is not JSON, such as a proxy's HTML page, as an *APIError.
func TestCreateChecksStatusBeforeDecoding(t *testing.T) {
	t.Parallel()
	calls := map[string]func(context.Context, checkly.Client) error{
		"POST /v1/dashboards": func(ctx context.Context, c checkly.Client) error {
			_, err := c.CreateDashboard(ctx, checkly.Dashboard{})
			return err
		},
		"POST /v1/maintenance-windows": func(ctx context.Context, c checkly.Client) error {
			_, err := c.CreateMaintenanceWindow(ctx, checkly.MaintenanceWindow{})
			return err
		},
		"POST /v1/private-locations": func(ctx context.Context, c checkly.Client) error {
			_, err := c.CreatePrivateLocation(ctx, checkly.PrivateLocation{})
			return err
		},
	}
	for request, call := range calls {
		request, call := request, call
		t.Run(request, func(t *testing.T) {
			t.Parallel()
			c := newErrorServer(t, errorReply{status: 502, body: "<html><title>502 Bad Gateway</title></html>"})
			err := call(context.Background(), c)
			want := request + ": 502 Bad Gateway: <html><title>502 Bad Gateway</title></html>"
			if err == nil || err.Error() != want {
				t.Errorf("want %q, got %v", want, err)
			}
		})
	}
}
