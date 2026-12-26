package server

import (
	"context"
	"errors"
	"fmt"
	"iter"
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
	if err := c.checkOpts("org", c.Opts.GitHubOrg); err != nil {
		return err
	}
	go c.poll(ctx, c.orgPoller())
	return nil
}

// StartEnterpriseRunners does the same as StartOrgRunners for the runners of the enterprise.
func (c *RunnerMetricsExporter) StartEnterpriseRunners(ctx context.Context) error {
	if err := c.checkOpts("enterprise", c.Opts.GitHubEnterprise); err != nil {
		return err
	}
	go c.poll(ctx, c.enterprisePoller())
	return nil
}

func (c *RunnerMetricsExporter) checkOpts(ownerType, owner string) error {
	if c.Opts.RunnersAPIPollSeconds <= 0 {
		return errors.New("runners polling not enabled")
	}
	if owner == "" {
		return fmt.Errorf("github %s not configured", ownerType)
	}
	if c.Opts.GitHubAPIToken == "" {
		return errors.New("github token not configured")
	}
	if c.GHClient == nil {
		return errors.New("github client not initialized")
	}
	return nil
}

func (c *RunnerMetricsExporter) poll(ctx context.Context, p *runnersPoller) {
	ticker := time.NewTicker(time.Duration(c.Opts.RunnersAPIPollSeconds) * time.Second)
	defer ticker.Stop()
	for {
		p.collect(ctx)
		select {
		case <-ticker.C:
		case <-ctx.Done():
			p.logger.Info("stopped polling for runner metrics")
			return
		}
	}
}

// runnersPoller updates the metrics of the runners of one organization or enterprise.
// It is not safe for concurrent use.
type runnersPoller struct {
	logger *slog.Logger
	// Only one of enterprise and org is set.
	enterprise, org string
	count           func(ctx context.Context) (runnerCounts, error)
	// exportedGroups are the runner groups that currently have series.
	exportedGroups map[string]struct{}
}

func (c *RunnerMetricsExporter) orgPoller() *runnersPoller {
	org, page := c.Opts.GitHubOrg, github.ListOptions{PerPage: runnersPageSize}
	return &runnersPoller{
		logger: c.Logger.With("org", org),
		org:    org,
		count: func(ctx context.Context) (runnerCounts, error) {
			return countRunners(
				c.GHClient.Actions.ListOrganizationRunnerGroupsIter(ctx, org, &github.ListOrgRunnerGroupOptions{ListOptions: page}),
				func(groupID int64) iter.Seq2[*github.Runner, error] {
					return c.GHClient.Actions.ListRunnerGroupRunnersIter(ctx, org, groupID, &page)
				})
		},
	}
}

func (c *RunnerMetricsExporter) enterprisePoller() *runnersPoller {
	enterprise, page := c.Opts.GitHubEnterprise, github.ListOptions{PerPage: runnersPageSize}
	return &runnersPoller{
		logger:     c.Logger.With("enterprise", enterprise),
		enterprise: enterprise,
		count: func(ctx context.Context) (runnerCounts, error) {
			return countRunners(
				c.GHClient.Enterprise.ListRunnerGroupsIter(ctx, enterprise, &github.ListEnterpriseRunnerGroupOptions{ListOptions: page}),
				func(groupID int64) iter.Seq2[*github.Runner, error] {
					return c.GHClient.Enterprise.ListRunnerGroupRunnersIter(ctx, enterprise, groupID, &page)
				})
		},
	}
}

// collect updates the runner metrics. They keep their last values when the API fails;
// actionsRunnersLastSuccess tells how old they are.
func (p *runnersPoller) collect(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, runnersPollTimeout)
	defer cancel()

	counts, err := p.count(ctx)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			p.logger.Error("failed to retrieve the self-hosted runners", "err", err)
		}
		return
	}

	p.setMetrics(counts)
	actionsRunnersLastSuccess.WithLabelValues(p.enterprise, p.org).SetToCurrentTime()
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

// runnerGroup is a runner group of an organization or an enterprise.
type runnerGroup interface {
	GetID() int64
	GetName() string
}

// countRunners lists the runners of every group, because GitHub does not return the group
// of a runner when listing all the runners.
func countRunners[G runnerGroup](groups iter.Seq2[G, error], runnersOf func(groupID int64) iter.Seq2[*github.Runner, error]) (runnerCounts, error) {
	counts := runnerCounts{}
	for group, err := range groups {
		if err != nil {
			return nil, fmt.Errorf("listing the runner groups: %w", err)
		}
		name := group.GetName()
		if counts[name] == nil {
			counts[name] = map[runnerState]int{}
		}

		for runner, err := range runnersOf(group.GetID()) {
			if err != nil {
				return nil, fmt.Errorf("listing the runners of the group %q: %w", name, err)
			}
			state := runnerState{status: "offline", busy: runner.GetBusy()}
			if runner.GetStatus() == "online" {
				state.status = "online"
			}
			counts[name][state]++
		}
	}

	return counts, nil
}

func (p *runnersPoller) setMetrics(counts runnerCounts) {
	exported := make(map[string]struct{}, len(counts))
	for group, byState := range counts {
		exported[group] = struct{}{}
		for _, state := range runnerStates {
			actionsRunners.WithLabelValues(p.enterprise, p.org, group, state.status, strconv.FormatBool(state.busy)).
				Set(float64(byState[state]))
		}
	}

	// Drop only the groups that are gone, so that a scrape never misses the others.
	for group := range p.exportedGroups {
		if _, ok := exported[group]; !ok {
			actionsRunners.DeletePartialMatch(prometheus.Labels{"enterprise": p.enterprise, "org": p.org, "runner_group": group})
		}
	}
	p.exportedGroups = exported
}
