package server

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	groupsPath  = "/orgs/test-org/actions/runner-groups"
	runnersPath = "/orgs/test-org/actions/runners"
)

func newTestRunnerExporter(t *testing.T, handler http.Handler) *RunnerMetricsExporter {
	t.Helper()

	actionsRunners.Reset()
	actionsRunnersLastSuccess.Reset()
	githubAPIRateLimitRemaining.Reset()

	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	exporter := NewRunnerMetricsExporter(slog.New(slog.DiscardHandler), Opts{
		GitHubOrg:             "test-org",
		GitHubAPIToken:        "token",
		GitHubAPIURL:          ts.URL,
		RunnersAPIPollSeconds: 3600,
	})
	require.NotNil(t, exporter.GHClient)
	return exporter
}

func respond(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}
}

func runnersValue(group, status, busy string) float64 {
	return testutil.ToFloat64(actionsRunners.WithLabelValues("", "test-org", group, status, busy))
}

func Test_RunnerMetricsExporter_collectOrgRunners(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc(groupsPath, respond(`{"total_count":2,"runner_groups":[{"id":1,"name":"Default"},{"id":2,"name":"empty"}]}`))
	mux.HandleFunc(runnersPath, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer token", r.Header.Get("Authorization"))
		assert.Equal(t, "100", r.URL.Query().Get("per_page"))
		w.Header().Set("X-RateLimit-Remaining", "4321")
		w.Header().Set("X-RateLimit-Resource", "core")
		if r.URL.Query().Get("page") == "2" {
			_, _ = w.Write([]byte(`{"total_count":5,"runners":[
				{"id":4,"runner_group_id":1,"status":"offline","busy":false},
				{"id":5,"runner_group_id":99,"status":"online","busy":false}]}`))
			return
		}
		w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?page=2>; rel="next"`, r.Host, runnersPath))
		_, _ = w.Write([]byte(`{"total_count":5,"runners":[
			{"id":1,"runner_group_id":1,"status":"online","busy":false},
			{"id":2,"runner_group_id":1,"status":"online","busy":false},
			{"id":3,"runner_group_id":1,"status":"online","busy":true}]}`))
	})
	exporter := newTestRunnerExporter(t, mux)

	exporter.collectOrgRunners(t.Context())

	require.NoError(t, testutil.CollectAndCompare(actionsRunners, strings.NewReader(`
# HELP actions_runners Number of self-hosted runners by runner group and state.
# TYPE actions_runners gauge
actions_runners{busy="false",enterprise="",org="test-org",runner_group="99",status="offline"} 0
actions_runners{busy="false",enterprise="",org="test-org",runner_group="99",status="online"} 1
actions_runners{busy="false",enterprise="",org="test-org",runner_group="Default",status="offline"} 1
actions_runners{busy="false",enterprise="",org="test-org",runner_group="Default",status="online"} 2
actions_runners{busy="false",enterprise="",org="test-org",runner_group="empty",status="offline"} 0
actions_runners{busy="false",enterprise="",org="test-org",runner_group="empty",status="online"} 0
actions_runners{busy="true",enterprise="",org="test-org",runner_group="99",status="offline"} 0
actions_runners{busy="true",enterprise="",org="test-org",runner_group="99",status="online"} 0
actions_runners{busy="true",enterprise="",org="test-org",runner_group="Default",status="offline"} 0
actions_runners{busy="true",enterprise="",org="test-org",runner_group="Default",status="online"} 1
actions_runners{busy="true",enterprise="",org="test-org",runner_group="empty",status="offline"} 0
actions_runners{busy="true",enterprise="",org="test-org",runner_group="empty",status="online"} 0
`)))
	assert.InDelta(t, float64(time.Now().Unix()), testutil.ToFloat64(actionsRunnersLastSuccess.WithLabelValues("", "test-org")), 60)
	assert.InDelta(t, 4321, testutil.ToFloat64(githubAPIRateLimitRemaining.WithLabelValues("core")), 0)
}

func Test_RunnerMetricsExporter_collectOrgRunners_DropsRemovedGroups(t *testing.T) {
	groups := `{"runner_groups":[{"id":1,"name":"kept"},{"id":2,"name":"removed"}]}`
	mux := http.NewServeMux()
	mux.HandleFunc(groupsPath, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(groups)) })
	mux.HandleFunc(runnersPath, respond(`{"runners":[]}`))
	exporter := newTestRunnerExporter(t, mux)

	exporter.collectOrgRunners(t.Context())
	assert.Equal(t, 8, testutil.CollectAndCount(actionsRunners))

	groups = `{"runner_groups":[{"id":1,"name":"kept"}]}`
	exporter.collectOrgRunners(t.Context())
	assert.Equal(t, 4, testutil.CollectAndCount(actionsRunners))
	assert.Zero(t, runnersValue("kept", "online", "false"))
}

func Test_RunnerMetricsExporter_collectOrgRunners_APIErrorKeepsMetrics(t *testing.T) {
	rateLimited := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-RateLimit-Limit", "5000")
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", fmt.Sprint(time.Now().Add(time.Hour).Unix()))
		w.WriteHeader(http.StatusForbidden)
	}
	forbidden := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }
	okGroups := respond(`{"runner_groups":[{"id":1,"name":"Default"}]}`)

	for name, tc := range map[string]struct{ groups, runners http.HandlerFunc }{
		"groups forbidden":     {groups: forbidden, runners: respond(`{"runners":[]}`)},
		"runners forbidden":    {groups: okGroups, runners: forbidden},
		"runners rate limited": {groups: okGroups, runners: rateLimited},
	} {
		t.Run(name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc(groupsPath, tc.groups)
			mux.HandleFunc(runnersPath, tc.runners)
			exporter := newTestRunnerExporter(t, mux)
			actionsRunners.WithLabelValues("", "test-org", "Default", "online", "false").Set(42)

			exporter.collectOrgRunners(t.Context())

			assert.InDelta(t, 42, runnersValue("Default", "online", "false"), 0)
			assert.Equal(t, 1, testutil.CollectAndCount(actionsRunners))
			assert.Zero(t, testutil.CollectAndCount(actionsRunnersLastSuccess))
		})
	}
}

func Test_RunnerMetricsExporter_StartOrgRunners_PollsAtStartAndStops(t *testing.T) {
	var polls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc(groupsPath, respond(`{"runner_groups":[]}`))
	mux.HandleFunc(runnersPath, func(w http.ResponseWriter, _ *http.Request) {
		polls.Add(1)
		_, _ = w.Write([]byte(`{"runners":[]}`))
	})
	exporter := newTestRunnerExporter(t, mux)
	var logs syncBuffer
	exporter.Logger = slog.New(slog.NewTextHandler(&logs, nil))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	require.NoError(t, exporter.StartOrgRunners(ctx))
	assert.Eventually(t, func() bool { return polls.Load() == 1 }, 5*time.Second, 10*time.Millisecond)
	cancel()

	assert.Eventually(t, func() bool {
		return strings.Contains(logs.String(), "stopped polling for org runner metrics")
	}, 5*time.Second, 10*time.Millisecond)
	assert.NotContains(t, logs.String(), "level=ERROR")
}

func Test_RunnerMetricsExporter_StartOrgRunners_NotConfigured(t *testing.T) {
	for name, tc := range map[string]struct {
		opts Opts
		want string
	}{
		"disabled": {opts: Opts{GitHubOrg: "o", GitHubAPIToken: "t"}, want: "runners polling not enabled"},
		"negative": {opts: Opts{GitHubOrg: "o", GitHubAPIToken: "t", RunnersAPIPollSeconds: -1}, want: "runners polling not enabled"},
		"no org":   {opts: Opts{GitHubAPIToken: "t", RunnersAPIPollSeconds: 60}, want: "github org not configured"},
		"no token": {opts: Opts{GitHubOrg: "o", RunnersAPIPollSeconds: 60}, want: "github token not configured"},
		"bad url":  {opts: Opts{GitHubOrg: "o", GitHubAPIToken: "t", RunnersAPIPollSeconds: 60, GitHubAPIURL: "://"}, want: "github client not initialized"},
	} {
		t.Run(name, func(t *testing.T) {
			exporter := NewRunnerMetricsExporter(slog.New(slog.DiscardHandler), tc.opts)
			assert.EqualError(t, exporter.StartOrgRunners(t.Context()), tc.want)
		})
	}
}
