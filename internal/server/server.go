package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/prometheus/common/version"
)

type Opts struct {
	MetricsPath          string
	ListenAddressMetrics string
	ListenAddressIngress string
	WebhookPath          string
	// GitHub webhook token.
	GitHubToken string
	// GitHub API token.
	GitHubAPIToken        string
	GitHubOrg             string
	GitHubUser            string
	GitHubEnterprise      string
	BillingAPIPollSeconds int
	// GitHubAPIURL is the base URL of the GitHub API. Empty means github.com.
	GitHubAPIURL string
	// RunnersAPIPollSeconds is the polling interval of the self-hosted runners. 0 disables it.
	RunnersAPIPollSeconds int
	// OmitBranchLabel registers the workflow metrics without the branch label.
	OmitBranchLabel bool
}

type Server struct {
	logger                  *slog.Logger
	serverMetrics           *http.Server
	serverIngress           *http.Server
	workflowMetricsExporter *WorkflowMetricsExporter
	billingExporter         *BillingMetricsExporter
	pollCancel              context.CancelFunc
	opts                    Opts
}

func NewServer(logger *slog.Logger, opts Opts) *Server {
	muxMetrics := http.NewServeMux()
	httpServerMetrics := &http.Server{
		Handler:           muxMetrics,
		ReadHeaderTimeout: 10 * time.Second,
	}

	billingExporter := NewBillingMetricsExporter(logger, opts)
	pollCtx, pollCancel := context.WithCancel(context.Background())
	err := billingExporter.StartOrgBilling(pollCtx)
	if err != nil {
		logger.Info("not exporting org billing", "reason", err)
	}
	err = billingExporter.StartUserBilling(pollCtx)
	if err != nil {
		logger.Info("not exporting user billing", "reason", err)
	}

	runnerExporter := NewRunnerMetricsExporter(logger, opts)
	err = runnerExporter.StartOrgRunners(pollCtx)
	if err != nil {
		logger.Info("not exporting org runners", "reason", err)
	}
	err = runnerExporter.StartEnterpriseRunners(pollCtx)
	if err != nil {
		logger.Info("not exporting enterprise runners", "reason", err)
	}

	muxIngress := http.NewServeMux()
	httpServerIngress := &http.Server{
		Handler:           muxIngress,
		ReadHeaderTimeout: 10 * time.Second,
	}

	workflowExporter := NewWorkflowMetricsExporter(logger, opts)
	server := &Server{
		logger:                  logger,
		serverMetrics:           httpServerMetrics,
		serverIngress:           httpServerIngress,
		workflowMetricsExporter: workflowExporter,
		billingExporter:         billingExporter,
		pollCancel:              pollCancel,
		opts:                    opts,
	}

	muxMetrics.Handle(opts.MetricsPath, promhttp.Handler())

	muxIngress.HandleFunc("/", server.handleRoot)
	muxIngress.HandleFunc(opts.WebhookPath, workflowExporter.HandleGHWebHook)

	return server
}

func (s *Server) Serve(_ context.Context) error {
	listenerMetrics, err := getListener(s.opts.ListenAddressMetrics, s.logger)
	if err != nil {
		return fmt.Errorf("get listener: %w", err)
	}

	listenerIgress, err := getListener(s.opts.ListenAddressIngress, s.logger)
	if err != nil {
		return fmt.Errorf("get listener: %w", err)
	}

	s.logger.Info("GitHub Actions Prometheus Exporter Metrics has successfully started")
	go func() {
		_ = s.serverMetrics.Serve(listenerMetrics)
	}()

	s.logger.Info("GitHub Actions Prometheus Exporter Ingress has successfully started")
	err = s.serverIngress.Serve(listenerIgress)
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("server ingress closed: %w", err)
	}

	return nil
}

func (s *Server) Shutdown(ctx context.Context) error {
	s.pollCancel()

	err := s.serverMetrics.Shutdown(ctx)
	if err != nil {
		return err
	}

	err = s.serverIngress.Shutdown(ctx)
	if err != nil {
		return err
	}

	return nil
}

func (s *Server) handleRoot(w http.ResponseWriter, _ *http.Request) {
	_, _ = w.Write([]byte(`<html>
		<head><title>GitHub Actions Exporter</title></head>
		<body>
		<h1>GitHub Actions Exporter</h1>
		<p> ` + version.Print("ghactions_exporter") + `  </p>
		</body>
		</html>
	`))
}

func getListener(listenAddress string, logger *slog.Logger) (net.Listener, error) {
	var listener net.Listener
	var err error

	if strings.HasPrefix(listenAddress, "unix:") {
		path, _, pathError := parseUnixSocketAddress(listenAddress)
		if pathError != nil {
			return listener, fmt.Errorf("parsing unix domain socket listen address %s failed: %w", listenAddress, pathError)
		}
		listener, err = net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	} else {
		listener, err = net.Listen("tcp", listenAddress)
	}

	if err != nil {
		return listener, err
	}

	logger.Info("Listening", "address", listenAddress)
	return listener, nil
}

func parseUnixSocketAddress(address string) (string, string, error) {
	addressParts := strings.Split(address, ":")
	addressPartsLength := len(addressParts)

	if addressPartsLength > 3 || addressPartsLength < 1 {
		return "", "", fmt.Errorf("address for unix domain socket has wrong format")
	}

	unixSocketPath := addressParts[1]
	requestPath := ""
	if addressPartsLength == 3 {
		requestPath = addressParts[2]
	}

	return unixSocketPath, requestPath, nil
}
