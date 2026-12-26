package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/google/go-github/v92/github"
	"github.com/prometheus/client_golang/prometheus"
)

const (
	// runnersPageSize is the maximum page size of the GitHub API.
	runnersPageSize = 100
	// runnersPollTimeout keeps a stuck request from blocking the following polls.
	runnersPollTimeout = time.Minute
)

// RunnerMetricsExporter polls the state of the self-hosted runners.
type RunnerMetricsExporter struct {
	GHClient *github.Client
	Logger   *slog.Logger
	Opts     Opts

	// exportedGroups are the runner groups that currently have series.
	// Only the polling goroutine uses it.
	exportedGroups map[string]struct{}
}

func NewRunnerMetricsExporter(logger *slog.Logger, opts Opts) *RunnerMetricsExporter {
	client, err := newGitHubClient(opts)
	if err != nil {
		logger.Error("failed to create the GitHub client for the runners", "err", err)
	}

	return &RunnerMetricsExporter{
		Logger:   logger,
		Opts:     opts,
		GHClient: client,
	}
}

// StartOrgRunners polls the runners of the organization right away and then on every
// interval, until ctx is done.
func (c *RunnerMetricsExporter) StartOrgRunners(ctx context.Context) error {
	if c.Opts.RunnersAPIPollSeconds <= 0 {
		return errors.New("runners polling not enabled")
	}
	if c.Opts.GitHubOrg == "" {
		return errors.New("github org not configured")
	}
	if c.Opts.GitHubAPIToken == "" {
		return errors.New("github token not configured")
	}
	if c.GHClient == nil {
		return errors.New("github client not initialized")
	}

	go func() {
		ticker := time.NewTicker(time.Duration(c.Opts.RunnersAPIPollSeconds) * time.Second)
		defer ticker.Stop()
		for {
			c.collectOrgRunners(ctx)
			select {
			case <-ticker.C:
			case <-ctx.Done():
				c.Logger.Info("stopped polling for org runner metrics")
				return
			}
		}
	}()

	return nil
}

// collectOrgRunners updates the runner metrics. They keep their last values when the API
// fails; actionsRunnersLastSuccess tells how old they are.
func (c *RunnerMetricsExporter) collectOrgRunners(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, runnersPollTimeout)
	defer cancel()

	org := c.Opts.GitHubOrg
	counts, err := c.countOrgRunners(ctx, org)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			c.Logger.Error("failed to retrieve the self-hosted runners for an org", "org", org, "err", err)
		}
		return
	}

	c.setRunnerMetrics("", org, counts)
	actionsRunnersLastSuccess.WithLabelValues("", org).SetToCurrentTime()
}

// runnerState holds the values of the status and busy labels.
type runnerState struct {
	status string
	busy   bool
}

// runnerStates are all the states exported for each group, so that a state without
// runners is reported as 0.
var runnerStates = []runnerState{
	{status: "online", busy: false},
	{status: "online", busy: true},
	{status: "offline", busy: false},
	{status: "offline", busy: true},
}

// runnerCounts is the number of runners in each state by runner group name.
type runnerCounts map[string]map[runnerState]int

// countOrgRunners matches the runners to their groups locally, which needs far fewer
// requests than listing the runners of every group.
func (c *RunnerMetricsExporter) countOrgRunners(ctx context.Context, org string) (runnerCounts, error) {
	page := github.ListOptions{PerPage: runnersPageSize}

	groupNames := map[int64]string{}
	counts := runnerCounts{}
	for group, err := range c.GHClient.Actions.ListOrganizationRunnerGroupsIter(ctx, org, &github.ListOrgRunnerGroupOptions{ListOptions: page}) {
		if err != nil {
			return nil, fmt.Errorf("listing the runner groups: %w", err)
		}
		groupNames[group.GetID()] = group.GetName()
		counts[group.GetName()] = map[runnerState]int{}
	}

	for runner, err := range c.GHClient.Actions.ListOrganizationRunnersIter(ctx, org, &github.ListRunnersOptions{ListOptions: page}) {
		if err != nil {
			return nil, fmt.Errorf("listing the runners: %w", err)
		}
		name, ok := groupNames[runner.GetRunnerGroupID()]
		if !ok {
			// The group is not visible to the token or was created after listing the groups.
			name = strconv.FormatInt(runner.GetRunnerGroupID(), 10)
		}
		if counts[name] == nil {
			counts[name] = map[runnerState]int{}
		}

		state := runnerState{status: "offline", busy: runner.GetBusy()}
		if runner.GetStatus() == "online" {
			state.status = "online"
		}
		counts[name][state]++
	}

	return counts, nil
}

func (c *RunnerMetricsExporter) setRunnerMetrics(enterprise, org string, counts runnerCounts) {
	exported := make(map[string]struct{}, len(counts))
	for group, byState := range counts {
		exported[group] = struct{}{}
		for _, state := range runnerStates {
			actionsRunners.WithLabelValues(enterprise, org, group, state.status, strconv.FormatBool(state.busy)).
				Set(float64(byState[state]))
		}
	}

	// Drop only the groups that are gone, so that a scrape never misses the others.
	for group := range c.exportedGroups {
		if _, ok := exported[group]; !ok {
			actionsRunners.DeletePartialMatch(prometheus.Labels{"enterprise": enterprise, "org": org, "runner_group": group})
		}
	}
	c.exportedGroups = exported
}
