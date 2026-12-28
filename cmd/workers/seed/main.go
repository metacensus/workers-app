// Command seed is the seed worker: it serves seed.v1 on task queue "seed" in
// one environment's Temporal namespace, writing datasets the image embeds
// through that environment's API.
package main

import (
	"context"
	"os"

	"go.uber.org/fx"

	"github.com/metacensus/workers-app/datasets"
	pb "github.com/metacensus/workers-app/gen/seed/v1"
	seed "github.com/metacensus/workers-app/lib/seed/v1"
	"github.com/metacensus/workers-app/lib/workers"
)

func main() {
	cfg, err := workers.LoadConfig(os.Getenv)
	if err != nil {
		workers.NewLogger().Error("configuration", "error", err)
		os.Exit(1)
	}
	fx.New(app(cfg)).Run()
}

// app is the worker's dependency graph over cfg.
func app(cfg *workers.Config) fx.Option {
	return fx.Options(
		fx.Supply(cfg),
		fx.Provide(
			environment,
			workers.NewLogger,
			activitiesConfig,
			workers.NewTemporalClient,
			workers.NewWorker,
		),
		seed.Module,
		fx.Invoke(seed.RegisterActivities, seed.RegisterWorkflows, workers.Run),
	)
}

// environment is the one the worker serves, which its workflows assert.
func environment(cfg *workers.Config) pb.Environment { return cfg.Environment }

// activitiesConfig reads the mounted seed secret and builds the API client
// and dataset reader the activities write with, and the results bucket's
// reader where the environment names one.
func activitiesConfig(cfg *workers.Config) (seed.ActivitiesConfig, error) {
	secret, err := seed.ReadSecret(cfg.SeedSecretPath)
	if err != nil {
		return seed.ActivitiesConfig{}, err
	}
	identities, err := seed.NewIdentities(secret)
	if err != nil {
		return seed.ActivitiesConfig{}, err
	}
	client, err := seed.NewHTTPClient(cfg.APIURL, nil)
	if err != nil {
		return seed.ActivitiesConfig{}, err
	}
	out := seed.ActivitiesConfig{
		Datasets:      seed.NewDatasets(datasets.FS),
		Identities:    identities,
		Client:        client,
		SigningOrigin: cfg.SigningOrigin,
	}
	if cfg.ResultsBucket != "" {
		if out.Results, err = seed.NewS3Archives(context.Background(), cfg.ResultsBucket, cfg.ResultsRegion); err != nil {
			return seed.ActivitiesConfig{}, err
		}
	}
	return out, nil
}
