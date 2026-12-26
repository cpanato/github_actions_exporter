// Package e2e runs the exporter binary against a fake GitHub API, and optionally the real one.
package e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	apiToken = "e2e-token"
	fakeOrg  = "e2e-org"
	waitFor  = 15 * time.Second
	tick     = 100 * time.Millisecond
)

// runner has the fields that GitHub returns. They do not include the runner group.
type runner struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	OS     string `json:"os"`
	Status string `json:"status"`
	Busy   bool   `json:"busy"`
}

// fakeGitHub serves the API endpoints that the exporter polls.
type fakeGitHub struct {
	mu            sync.Mutex
	runners       []runner
	failing       bool
	runnerCalls   int
	billingCalls  int
	unauthorized  int
	unknownRoutes []string
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	w.Header().Set("X-RateLimit-Limit", "5000")
	w.Header().Set("X-RateLimit-Remaining", "4999")
	w.Header().Set("X-RateLimit-Resource", "core")

	if r.Header.Get("Authorization") != "Bearer "+apiToken {
		f.unauthorized++
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	var body any
	switch r.URL.Path {
	case "/api/v3/orgs/e2e-org/actions/runner-groups":
		body = map[string]any{"total_count": 1, "runner_groups": []map[string]any{{"id": 1, "name": "Default"}}}
	case "/api/v3/orgs/e2e-org/actions/runner-groups/1/runners":
		f.runnerCalls++
		if f.failing {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		body = map[string]any{"total_count": len(f.runners), "runners": f.runners}
	case "/api/v3/enterprises/e2e-enterprise/actions/runner-groups":
		body = map[string]any{"total_count": 1, "runner_groups": []map[string]any{{"id": 7, "name": "Default"}}}
	case "/api/v3/enterprises/e2e-enterprise/actions/runner-groups/7/runners":
		body = map[string]any{"total_count": 1, "runners": []runner{{ID: 2, Name: "runner-2", OS: "Linux", Status: "online", Busy: true}}}
	case "/api/v3/organizations/e2e-org/settings/billing/usage":
		f.billingCalls++
		body = map[string]any{"usageItems": []any{}}
	default:
		f.unknownRoutes = append(f.unknownRoutes, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(body)
}

func (f *fakeGitHub) set(failing bool, runners ...runner) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failing = failing
	f.runners = runners
}

func (f *fakeGitHub) calls() (runners, billing int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.runnerCalls, f.billingCalls
}

// start serves the fake API and returns its URL.
func (f *fakeGitHub) start(t *testing.T) string {
	t.Helper()

	api := httptest.NewServer(f)
	t.Cleanup(func() {
		api.Close()
		f.mu.Lock()
		defer f.mu.Unlock()
		assert.Zero(t, f.unauthorized)
		assert.Empty(t, f.unknownRoutes)
	})
	return api.URL + "/api/v3"
}

// startExporter runs the binary and returns the URL of its metrics.
func startExporter(t *testing.T, apiURL, token, org string, args ...string) string {
	t.Helper()

	bin := filepath.Join(t.TempDir(), "exporter")
	out, err := exec.Command("go", "build", "-o", bin, "..").CombinedOutput()
	require.NoError(t, err, string(out))

	metricsAddr := freeAddr(t)
	cmd := exec.Command(bin, append([]string{
		"--web.listen-address=" + metricsAddr,
		"--web.listen-address-ingress=" + freeAddr(t),
		"--gh.github-org=" + org,
	}, args...)...)
	// The environment is not inherited, as it could configure the exporter.
	cmd.Env = []string{
		"GITHUB_WEBHOOK_TOKEN=e2e-secret",
		"GITHUB_API_TOKEN=" + token,
		"GITHUB_API_URL=" + apiURL,
	}
	var logs bytes.Buffer
	cmd.Stdout = &logs
	cmd.Stderr = &logs
	require.NoError(t, cmd.Start())

	t.Cleanup(func() {
		assert.NoError(t, cmd.Process.Signal(syscall.SIGTERM))
		timer := time.AfterFunc(waitFor, func() { _ = cmd.Process.Kill() })
		defer timer.Stop()
		assert.NoError(t, cmd.Wait(), "the exporter should exit cleanly")
		if t.Failed() {
			t.Logf("exporter logs:\n%s", logs.String())
		}
	})

	return "http://" + metricsAddr + "/metrics"
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	return l.Addr().String()
}

// scrape returns the metrics, or nothing while the exporter is not serving them.
func scrape(url string) string {
	client := http.Client{Timeout: 5 * time.Second}
	res, err := client.Get(url)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return ""
	}
	return string(body)
}

// runnersMetrics renders the expected samples of a runner group.
func runnersMetrics(org, group, idle, busy, offline string) []string {
	sample := func(busy, status, value string) string {
		return `actions_runners{busy="` + busy + `",enterprise="",org="` + org + `",runner_group="` + group + `",status="` + status + `"} ` + value + "\n"
	}
	return []string{
		sample("false", "online", idle),
		sample("true", "online", busy),
		sample("false", "offline", offline),
	}
}

func waitForMetrics(t *testing.T, url string, timeout time.Duration, step string, want []string) {
	t.Helper()
	require.Eventually(t, func() bool {
		got := scrape(url)
		for _, sample := range want {
			if !strings.Contains(got, sample) {
				return false
			}
		}
		return true
	}, timeout, tick, "%s: want %v", step, want)
	t.Logf("%s: ok", step)
}

func Test_RunnerLifecycle(t *testing.T) {
	r := runner{ID: 1, Name: "runner-1", OS: "Linux", Status: "online"}
	gh := &fakeGitHub{runners: []runner{r}}
	url := startExporter(t, gh.start(t), apiToken, fakeOrg, "--gh.github-enterprise=e2e-enterprise", "--gh.runners-poll-seconds=1", "--gh.billing-poll-seconds=1")

	waitForMetrics(t, url, waitFor, "idle", runnersMetrics(fakeOrg, "Default", "1", "0", "0"))
	waitForMetrics(t, url, waitFor, "enterprise", []string{
		`actions_runners{busy="true",enterprise="e2e-enterprise",org="",runner_group="Default",status="online"} 1` + "\n",
	})
	metrics := scrape(url)
	assert.Contains(t, metrics, `github_api_rate_limit_remaining{resource="core"} 4999`)
	assert.Contains(t, metrics, `actions_runners_last_success_timestamp_seconds{enterprise="",org="e2e-org"}`)

	r.Busy = true
	gh.set(false, r)
	waitForMetrics(t, url, waitFor, "busy", runnersMetrics(fakeOrg, "Default", "0", "1", "0"))

	r.Busy, r.Status = false, "offline"
	gh.set(false, r)
	waitForMetrics(t, url, waitFor, "offline", runnersMetrics(fakeOrg, "Default", "0", "0", "1"))

	// While the API fails, the last values stay.
	gh.set(true)
	before, _ := gh.calls()
	require.Eventually(t, func() bool {
		calls, _ := gh.calls()
		return calls >= before+2
	}, waitFor, tick, "the exporter should keep polling")
	waitForMetrics(t, url, waitFor, "API failing", runnersMetrics(fakeOrg, "Default", "0", "0", "1"))

	gh.set(false)
	waitForMetrics(t, url, waitFor, "removed", runnersMetrics(fakeOrg, "Default", "0", "0", "0"))
}

func Test_RunnersNotPolledByDefault(t *testing.T) {
	gh := &fakeGitHub{}
	url := startExporter(t, gh.start(t), apiToken, fakeOrg, "--gh.billing-poll-seconds=1")

	require.Eventually(t, func() bool {
		_, billing := gh.calls()
		return billing >= 2
	}, waitFor, tick, "billing should use the configured API URL")

	runners, _ := gh.calls()
	assert.Zero(t, runners)
	metrics := scrape(url)
	assert.NotEmpty(t, metrics)
	assert.NotContains(t, metrics, "actions_runners")
}
