package e2e

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/go-github/v92/github"
	"github.com/stretchr/testify/require"
)

const (
	runnerImage = "ghcr.io/actions/actions-runner:latest"
	// The workflow that keeps the runner busy, and the branch it is on.
	busyWorkflow = "exporter-e2e.yml"
	busyBranch   = "exporter-e2e"
	// GitHub takes a while to start jobs and to notice that a runner is gone.
	realWaitFor = 2 * time.Minute
)

// Test_RealRunnerLifecycle follows a real runner. It uses its own runner group, so that
// the other runners of the organization do not change the result.
func Test_RealRunnerLifecycle(t *testing.T) {
	token, org, repo := os.Getenv("E2E_GITHUB_TOKEN"), os.Getenv("E2E_GITHUB_ORG"), os.Getenv("E2E_GITHUB_REPO")
	if token == "" || org == "" || repo == "" {
		t.Skip("E2E_GITHUB_TOKEN, E2E_GITHUB_ORG and E2E_GITHUB_REPO are not set")
	}

	ctx := t.Context()
	client, err := github.NewClient(github.WithAuthToken(token))
	require.NoError(t, err)
	// The runner, its label and its group have the same name.
	name := fmt.Sprintf("exporter-e2e-%d", time.Now().UnixNano())

	groupID := createRunnerGroup(t, client, org, repo, name)
	url := startExporter(t, "https://api.github.com/", token, org, "--gh.runners-poll-seconds=5", "--gh.billing-poll-seconds=3600")
	waitForMetrics(t, url, realWaitFor, "empty group", runnersMetrics(org, name, "0", "0", "0"))

	startRunner(t, client, org, name)
	waitForMetrics(t, url, realWaitFor, "idle", runnersMetrics(org, name, "1", "0", "0"))

	runBusyJob(t, client, org, repo, name)
	waitForMetrics(t, url, realWaitFor, "busy", runnersMetrics(org, name, "0", "1", "0"))
	waitForMetrics(t, url, realWaitFor, "idle after the job", runnersMetrics(org, name, "1", "0", "0"))

	out, err := exec.Command("docker", "stop", name).CombinedOutput()
	require.NoError(t, err, string(out))
	waitForMetrics(t, url, realWaitFor, "offline", runnersMetrics(org, name, "0", "0", "1"))

	require.NoError(t, removeRunners(ctx, client, org, groupID))
	waitForMetrics(t, url, realWaitFor, "removed", runnersMetrics(org, name, "0", "0", "0"))

	_, err = client.Actions.DeleteOrganizationRunnerGroup(ctx, org, groupID)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		metrics := scrape(url)
		return metrics != "" && !strings.Contains(metrics, name)
	}, realWaitFor, tick, "the metrics of a deleted group should be dropped")
}

// createRunnerGroup creates a group that only repo can use, and deletes it after the test.
func createRunnerGroup(t *testing.T, client *github.Client, org, repo, name string) int64 {
	t.Helper()

	repository, _, err := client.Repositories.Get(t.Context(), org, repo)
	require.NoError(t, err)
	require.True(t, repository.GetPrivate(), "the repository must be private, as anyone could use the runner otherwise")

	group, _, err := client.Actions.CreateOrganizationRunnerGroup(t.Context(), org, github.CreateRunnerGroupRequest{
		Name:                  &name,
		Visibility:            new("selected"),
		SelectedRepositoryIDs: []int64{repository.GetID()},
	})
	require.NoError(t, err)

	t.Cleanup(func() {
		// The context of the test is already done here.
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := removeRunners(ctx, client, org, group.GetID()); err != nil && !isNotFound(err) {
			t.Errorf("removing the runners of the group %q: %v", name, err)
		}
		if _, err := client.Actions.DeleteOrganizationRunnerGroup(ctx, org, group.GetID()); err != nil && !isNotFound(err) {
			t.Errorf("deleting the runner group %q: %v", name, err)
		}
	})
	return group.GetID()
}

func removeRunners(ctx context.Context, client *github.Client, org string, groupID int64) error {
	runners, _, err := client.Actions.ListRunnerGroupRunners(ctx, org, groupID, nil)
	if err != nil {
		return err
	}
	for _, r := range runners.Runners {
		if _, err := client.Actions.RemoveOrganizationRunner(ctx, org, r.GetID()); err != nil {
			return err
		}
	}
	return nil
}

func isNotFound(err error) bool {
	res, ok := errors.AsType[*github.ErrorResponse](err)
	return ok && res.Response.StatusCode == http.StatusNotFound
}

// startRunner registers a runner in the group and runs it in a container.
func startRunner(t *testing.T, client *github.Client, org, name string) {
	t.Helper()

	registration, _, err := client.Actions.CreateOrganizationRegistrationToken(t.Context(), org)
	require.NoError(t, err)

	cmd := exec.Command("docker", "run", "--detach", "--name", name,
		"--env", "RUNNER_TOKEN", "--env", "RUNNER_URL=https://github.com/"+org, "--env", "RUNNER="+name,
		runnerImage, "bash", "-c",
		`./config.sh --unattended --url "$RUNNER_URL" --token "$RUNNER_TOKEN" --name "$RUNNER" --runnergroup "$RUNNER" --no-default-labels --labels "$RUNNER" && exec ./run.sh`)
	cmd.Env = append(os.Environ(), "RUNNER_TOKEN="+registration.GetToken())
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := exec.Command("docker", "logs", name).CombinedOutput()
			t.Logf("runner logs:\n%s", logs)
		}
		_ = exec.Command("docker", "rm", "--force", name).Run()
	})
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

// runBusyJob starts a job on the runner, and cancels it after the test if it is not done.
func runBusyJob(t *testing.T, client *github.Client, org, repo, name string) {
	t.Helper()

	run, _, err := client.Actions.CreateWorkflowDispatchEventByFileName(t.Context(), org, repo, busyWorkflow, github.CreateWorkflowDispatchEventRequest{
		Ref:              busyBranch,
		Inputs:           map[string]any{"runner": name},
		ReturnRunDetails: new(true),
	})
	require.NoError(t, err)

	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		// This fails when the job is already done.
		_, _ = client.Actions.CancelWorkflowRunByID(ctx, org, repo, run.GetWorkflowRunID())
	})
}
