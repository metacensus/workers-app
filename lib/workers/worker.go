package workers

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"go.temporal.io/sdk/client"
	tlog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"go.uber.org/fx"

	"github.com/metacensus/library-api/go/kit"
	"github.com/metacensus/library-api/go/kit/propagate"

	pb "github.com/metacensus/workers-app/gen/seed/v1"
)

// NewTemporalClient dials the worker's namespace over mTLS when the TLS paths
// are set, and in plaintext when none is.
func NewTemporalClient(lc fx.Lifecycle, cfg *Config, logger *slog.Logger) (client.Client, error) {
	opts := clientOptions(cfg, logger)
	if cfg.TLSCertPath != "" {
		tlsCfg, err := loadTLS(cfg)
		if err != nil {
			return nil, err
		}
		opts.ConnectionOptions = client.ConnectionOptions{TLS: tlsCfg}
	}
	c, err := client.Dial(opts)
	if err != nil {
		return nil, fmt.Errorf("dial temporal at %s: %w", cfg.TemporalAddress, err)
	}
	lc.Append(fx.StopHook(c.Close))
	return c, nil
}

// clientOptions are the client's address and namespace, the request id's
// propagator and the SDK's logger, which writes through logger.
func clientOptions(cfg *Config, logger *slog.Logger) client.Options {
	return client.Options{
		HostPort:           cfg.TemporalAddress,
		Namespace:          cfg.TemporalNamespace,
		Logger:             tlog.NewStructuredLogger(logger),
		ContextPropagators: []workflow.ContextPropagator{propagate.RequestID()},
	}
}

func loadTLS(cfg *Config) (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(cfg.TLSCertPath, cfg.TLSKeyPath)
	if err != nil {
		return nil, fmt.Errorf("load temporal client certificate: %w", err)
	}
	caPEM, err := os.ReadFile(cfg.TLSCAPath)
	if err != nil {
		return nil, fmt.Errorf("read temporal CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("temporal CA holds no PEM certificate")
	}
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		RootCAs:      pool,
		ServerName:   cfg.TLSServerName,
		MinVersion:   tls.VersionTLS12,
	}, nil
}

// NewLogger is the worker's one logger: JSON on stderr, each record carrying
// the request id of the context it is logged with.
func NewLogger() *slog.Logger { return kit.NewLogger(os.Stderr) }

// NewWorker is the worker on seed.v1's task queue, the one its generated
// child workflow and activity options name.
func NewWorker(c client.Client) worker.Worker {
	return worker.New(c, pb.SeedTaskQueue, worker.Options{})
}

// healthTimeout bounds the readiness check's call to Temporal.
const healthTimeout = 5 * time.Second

// Handler serves /health, which answers 200 while the process answers, and
// /ready, which answers 200 while Temporal answers and 503 naming the check
// otherwise, behind the request id and the access log.
func Handler(log *slog.Logger, ping func(context.Context) error) http.Handler {
	live, ready := kit.Health(kit.Check{Name: "temporal", Timeout: healthTimeout, Ping: ping})
	mux := http.NewServeMux()
	mux.Handle("/health", live)
	mux.Handle("/ready", ready)
	return kit.Handler(log, mux)
}

// Run starts the worker and its healthcheck with the fx lifecycle, and stops
// both with it. /health and /ready answer as Handler says.
func Run(lc fx.Lifecycle, sd fx.Shutdowner, w worker.Worker, c client.Client, cfg *Config, log *slog.Logger) {
	ping := func(ctx context.Context) error {
		_, err := c.CheckHealth(ctx, &client.CheckHealthRequest{})
		return err
	}
	srv := &http.Server{Addr: cfg.HealthCheckAddress, Handler: Handler(log, ping), ReadHeaderTimeout: 5 * time.Second}

	lc.Append(fx.Hook{
		OnStart: func(context.Context) error {
			go func() {
				if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
					log.Error("healthcheck", "error", err)
					if err := sd.Shutdown(fx.ExitCode(1)); err != nil {
						log.Error("healthcheck: shut down", "error", err)
					}
				}
			}()
			if err := w.Start(); err != nil {
				return fmt.Errorf("start worker: %w", err)
			}
			log.Info("worker serving", "version", Version, "environment", EnvironmentName(cfg.Environment), "namespace", cfg.TemporalNamespace, "task_queue", pb.SeedTaskQueue)
			return nil
		},
		OnStop: func(ctx context.Context) error {
			w.Stop()
			return srv.Shutdown(ctx)
		},
	})
}
