package workers

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
	"go.uber.org/fx"

	pb "github.com/metacensus/workers-app/gen/seed/v1"
)

// NewTemporalClient dials the worker's namespace over mTLS when the TLS paths
// are set, and in plaintext when none is.
func NewTemporalClient(lc fx.Lifecycle, cfg *Config) (client.Client, error) {
	opts := client.Options{HostPort: cfg.TemporalAddress, Namespace: cfg.TemporalNamespace}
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

// NewWorker is the worker on seed.v1's task queue, the one its generated
// child workflow and activity options name.
func NewWorker(c client.Client) worker.Worker {
	return worker.New(c, pb.SeedTaskQueue, worker.Options{})
}

// Run starts the worker and its healthcheck with the fx lifecycle, and stops
// both with it. /health and /ready answer 200 while Temporal answers.
func Run(lc fx.Lifecycle, sd fx.Shutdowner, w worker.Worker, c client.Client, cfg *Config) {
	mux := http.NewServeMux()
	health := func(rw http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if _, err := c.CheckHealth(ctx, &client.CheckHealthRequest{}); err != nil {
			rw.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		rw.WriteHeader(http.StatusOK)
	}
	mux.HandleFunc("/health", health)
	mux.HandleFunc("/ready", health)
	srv := &http.Server{Addr: cfg.HealthCheckAddress, Handler: mux, ReadHeaderTimeout: 5 * time.Second}

	lc.Append(fx.Hook{
		OnStart: func(context.Context) error {
			go func() {
				if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
					log.Printf("healthcheck: %v", err)
					if err := sd.Shutdown(fx.ExitCode(1)); err != nil {
						log.Printf("healthcheck: shut down: %v", err)
					}
				}
			}()
			if err := w.Start(); err != nil {
				return fmt.Errorf("start worker: %w", err)
			}
			log.Printf("worker %s serving %s, namespace %s, task queue %s", Version, EnvironmentName(cfg.Environment), cfg.TemporalNamespace, pb.SeedTaskQueue)
			return nil
		},
		OnStop: func(ctx context.Context) error {
			w.Stop()
			return srv.Shutdown(ctx)
		},
	})
}
