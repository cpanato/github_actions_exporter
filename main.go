package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"

	"github.com/alecthomas/kingpin/v2"
	"github.com/cpanato/github_actions_exporter/internal/server"
	"github.com/prometheus/client_golang/prometheus"
	collectors_version "github.com/prometheus/client_golang/prometheus/collectors/version"
	"github.com/prometheus/common/promslog"
	promslogflag "github.com/prometheus/common/promslog/flag"
	"github.com/prometheus/common/version"
)

var (
	listenAddressMetrics        = kingpin.Flag("web.listen-address", "Address to listen on for metrics.").Default(":9101").String()
	listenAddressIngress        = kingpin.Flag("web.listen-address-ingress", "Address to listen on for web interface and receive webhook.").Default(":8065").String()
	metricsPath                 = kingpin.Flag("web.telemetry-path", "Path under which to expose metrics.").Default("/metrics").String()
	ghWebHookPath               = kingpin.Flag("web.gh-webhook-path", "Path that will be called by the GitHub webhook.").Default("/gh_event").String()
	githubWebhookToken          = kingpin.Flag("gh.github-webhook-token", "GitHub Webhook Token.").Envar("GITHUB_WEBHOOK_TOKEN").Default("").String()
	gitHubAPIToken              = kingpin.Flag("gh.github-api-token", "GitHub API Token.").Envar("GITHUB_API_TOKEN").Default("").String()
	gitHubOrg                   = kingpin.Flag("gh.github-org", "GitHub Organization.").Envar("GITHUB_ORG").Default("").String()
	gitHubUser                  = kingpin.Flag("gh.github-user", "GitHub User.").Default("").String()
	gitHubEnterprise            = kingpin.Flag("gh.github-enterprise", "GitHub Enterprise slug, to collect the metrics of its self-hosted runners.").Envar("GITHUB_ENTERPRISE").Default("").String()
	gitHubBillingPollingSeconds = kingpin.Flag("gh.billing-poll-seconds", "Frequency at which to poll billing API.").Envar("BILLING_POLL_SECONDS").Default("5").Int()
	gitHubAPIURL                = kingpin.Flag("gh.github-api-url", "Base URL of the GitHub API, e.g. https://github.example.com/api/v3/ for GitHub Enterprise Server.").Envar("GITHUB_API_URL").Default("https://api.github.com/").String()
	gitHubRunnersPollingSeconds = kingpin.Flag("gh.runners-poll-seconds", "Frequency at which to poll the self-hosted runners API of the organization and the enterprise. 0 disables it.").Envar("RUNNERS_POLL_SECONDS").Default("0").Int()
	omitBranchLabel             = kingpin.Flag("metrics.omit-branch-label", "Omit the branch label from the workflow metrics, so all branches of a workflow share the same series.").Envar("GITHUB_METRICS_OMIT_BRANCH").Default("false").Bool()
)

func init() {
	prometheus.MustRegister(collectors_version.NewCollector("ghactions_exporter"))
}

func main() {
	promslogConfig := &promslog.Config{}
	promslogflag.AddFlags(kingpin.CommandLine, promslogConfig)
	kingpin.Version(version.Print("ghactions_exporter"))
	kingpin.HelpFlag.Short('h')
	kingpin.Parse()
	logger := promslog.New(promslogConfig)

	logger.Info("Starting ghactions_exporter", "version", version.Info())
	logger.Info("Build context", "build_context", version.BuildContext())

	if err := validateFlags(*githubWebhookToken); err != nil {
		logger.Error("Missing configure flags", "err", err)
		os.Exit(1)
	}

	signalChan := make(chan os.Signal, 1)
	signal.Notify(signalChan, os.Interrupt, syscall.SIGTERM)

	srv := server.NewServer(logger, server.Opts{
		WebhookPath:           *ghWebHookPath,
		ListenAddressMetrics:  *listenAddressMetrics,
		ListenAddressIngress:  *listenAddressIngress,
		MetricsPath:           *metricsPath,
		GitHubToken:           *githubWebhookToken,
		GitHubAPIToken:        *gitHubAPIToken,
		GitHubUser:            *gitHubUser,
		GitHubOrg:             *gitHubOrg,
		GitHubEnterprise:      *gitHubEnterprise,
		BillingAPIPollSeconds: *gitHubBillingPollingSeconds,
		GitHubAPIURL:          *gitHubAPIURL,
		RunnersAPIPollSeconds: *gitHubRunnersPollingSeconds,
		OmitBranchLabel:       *omitBranchLabel,
	})
	go func() {
		err := srv.Serve(context.Background())
		if err != nil {
			logger.Error("Server closed", "err", err)
		} else {
			logger.Info("Server closed")
		}
	}()

	logger.Info("Signal received. Exiting...", "signal", (<-signalChan).String())
	err := srv.Shutdown(context.Background())
	if err != nil {
		logger.Error("Error occurred while closing the server", "err", err)
		os.Exit(1)
	}
	os.Exit(0)
}

func validateFlags(token string) error {
	if token == "" {
		return errors.New("please configure the GitHub Webhook Token")
	}
	return nil
}
