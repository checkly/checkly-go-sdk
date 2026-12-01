package checkly_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/checkly/checkly-go-sdk/v2"
	"github.com/google/go-cmp/cmp"
)

// The API rejects an empty browsers list, and its create and update schemas
// default an omitted one, so the payload leaves out a nil or empty list and
// sends any other list as given.
func TestPlaywrightCheckPayloadBrowsers(t *testing.T) {
	t.Parallel()
	methods := map[string]struct {
		method string
		path   string
		status int
		call   func(checkly.Client, checkly.PlaywrightCheck) error
	}{
		"create": {
			method: http.MethodPost,
			path:   "/v1/checks/playwright?autoAssignAlerts=false",
			status: http.StatusCreated,
			call: func(c checkly.Client, check checkly.PlaywrightCheck) error {
				_, err := c.CreatePlaywrightCheck(context.Background(), check)
				return err
			},
		},
		"update": {
			method: http.MethodPut,
			path:   "/v1/checks/playwright/id1?autoAssignAlerts=false",
			status: http.StatusOK,
			call: func(c checkly.Client, check checkly.PlaywrightCheck) error {
				_, err := c.UpdatePlaywrightCheck(context.Background(), "id1", check)
				return err
			},
		},
	}
	browsers := map[string]struct {
		browsers []string
		want     string // serialized value; empty means the key is absent
	}{
		"nil":   {browsers: nil},
		"empty": {browsers: []string{}},
		"set":   {browsers: []string{"chromium", "firefox"}, want: `["chromium","firefox"]`},
	}
	for methodName, m := range methods {
		for browsersName, b := range browsers {
			m, b := m, b
			t.Run(methodName+"/"+browsersName, func(t *testing.T) {
				t.Parallel()
				validate := func(t *testing.T, body []byte) {
					if b.want == "" {
						assertRawBodyKeyAbsent(t, body, "browsers")
					} else {
						assertRawBodyField(t, body, "browsers", b.want)
					}
				}
				ts := cannedResponseServer(t, m.method, m.path, validate, m.status, "PlaywrightCheck.json")
				defer ts.Close()
				client := newTestClient(t, checkly.WithBaseURL(ts.URL), checkly.WithAuth("dummy-key", testAccountID), checkly.WithHTTPClient(ts.Client()))
				if err := m.call(client, checkly.PlaywrightCheck{Name: "Playwright check", Browsers: b.browsers}); err != nil {
					t.Error(err)
				}
			})
		}
	}
}

// playwrightCheckCalls are the client calls that return a Playwright check.
var playwrightCheckCalls = map[string]struct {
	status int
	call   func(checkly.Client, checkly.PlaywrightCheck) (*checkly.PlaywrightCheck, error)
}{
	"create": {
		status: http.StatusCreated,
		call: func(c checkly.Client, check checkly.PlaywrightCheck) (*checkly.PlaywrightCheck, error) {
			return c.CreatePlaywrightCheck(context.Background(), check)
		},
	},
	"update": {
		status: http.StatusOK,
		call: func(c checkly.Client, check checkly.PlaywrightCheck) (*checkly.PlaywrightCheck, error) {
			return c.UpdatePlaywrightCheck(context.Background(), "id1", check)
		},
	},
	"get": {
		status: http.StatusOK,
		call: func(c checkly.Client, _ checkly.PlaywrightCheck) (*checkly.PlaywrightCheck, error) {
			return c.GetPlaywrightCheck(context.Background(), "id1")
		},
	},
	"get any check": {
		status: http.StatusOK,
		call: func(c checkly.Client, _ checkly.PlaywrightCheck) (*checkly.PlaywrightCheck, error) {
			check, err := c.GetCheck(context.Background(), "id1")
			if err != nil {
				return nil, err
			}
			return check.(*checkly.PlaywrightCheck), nil
		},
	},
}

func TestPlaywrightCheckDecodesResolvedEngineVersion(t *testing.T) {
	t.Parallel()
	release := "24.11.1"
	responses := map[string]struct {
		field string
		want  *string
	}{
		"release": {field: `"resolvedEngineVersion":"24.11.1"`, want: &release},
		"null":    {field: `"resolvedEngineVersion":null`},
	}
	for callName, c := range playwrightCheckCalls {
		for responseName, r := range responses {
			c, r := c, r
			t.Run(callName+"/"+responseName, func(t *testing.T) {
				t.Parallel()
				client, _ := newRecordingServer(t, c.status, `{"id":"id1","checkType":"PLAYWRIGHT",`+r.field+`}`)
				got, err := c.call(client, checkly.PlaywrightCheck{Name: "Playwright check"})
				if err != nil {
					t.Fatal(err)
				}
				if !cmp.Equal(r.want, got.ResolvedEngineVersion) {
					t.Error(cmp.Diff(r.want, got.ResolvedEngineVersion))
				}
			})
		}
	}
}

func TestPlaywrightCheckDecodesResolvedEngine(t *testing.T) {
	t.Parallel()
	node, bun := checkly.PlaywrightEngineNode, checkly.PlaywrightEngineBun
	responses := map[string]struct {
		field string
		want  *checkly.PlaywrightEngine
	}{
		"node": {field: `"resolvedEngine":"node"`, want: &node},
		"bun":  {field: `"resolvedEngine":"bun"`, want: &bun},
		"null": {field: `"resolvedEngine":null`},
	}
	for callName, c := range playwrightCheckCalls {
		for responseName, r := range responses {
			c, r := c, r
			t.Run(callName+"/"+responseName, func(t *testing.T) {
				t.Parallel()
				client, _ := newRecordingServer(t, c.status, `{"id":"id1","checkType":"PLAYWRIGHT",`+r.field+`}`)
				got, err := c.call(client, checkly.PlaywrightCheck{Name: "Playwright check"})
				if err != nil {
					t.Fatal(err)
				}
				if !cmp.Equal(r.want, got.ResolvedEngine) {
					t.Error(cmp.Diff(r.want, got.ResolvedEngine))
				}
			})
		}
	}
}

func TestPlaywrightCheckPayloadOmitsResolvedEngineVersion(t *testing.T) {
	t.Parallel()
	engine := checkly.PlaywrightEngineNode
	version, release := "^24", "24.11.1"
	check := checkly.PlaywrightCheck{
		Name:                  "Playwright check",
		Engine:                &engine,
		EngineVersion:         &version,
		ResolvedEngineVersion: &release,
		ResolvedEngine:        &engine,
	}
	for _, callName := range []string{"create", "update"} {
		c := playwrightCheckCalls[callName]
		t.Run(callName, func(t *testing.T) {
			t.Parallel()
			client, lastBody := newRecordingServer(t, c.status, `{"id":"id1","checkType":"PLAYWRIGHT"}`)
			if _, err := c.call(client, check); err != nil {
				t.Fatal(err)
			}
			body := lastBody()
			assertRawBodyKeyAbsent(t, body, "resolvedEngineVersion")
			assertRawBodyKeyAbsent(t, body, "resolvedEngine")
			assertRawBodyField(t, body, "engineVersion", `"^24"`)
		})
	}
}
