// Package workers is what every worker of the App namespaces shares: its
// configuration from the environment, its Temporal client, its healthcheck
// and its lifecycle.
package workers

import (
	"errors"
	"fmt"
	"strings"

	"github.com/metacensus/library-api/go/kit/env"

	pb "github.com/metacensus/workers-app/gen/seed/v1"
)

// Version is the release the image was built from, set by the Dockerfile's
// -ldflags -X.
var Version = "dev"

// Config is a worker's environment, injected at start. The environment it
// serves is its identity (P1): it names the Temporal namespace, the API and
// the seed secret, and no workflow input can change it.
type Config struct {
	// Environment is ENVIRONMENT: staging or production.
	Environment pb.Environment
	// Temporal is the connection to the frontend; its namespace must be
	// app-<environment>, the worker's namespace.
	Temporal env.Temporal
	// HealthCheckAddress is HEALTH_CHECK_ADDRESS, where /health and /ready listen.
	HealthCheckAddress string
	// APIURL is API_URL, the environment's API origin, reached in-cluster.
	APIURL string
	// SigningOrigin is SIGNING_ORIGIN, one of the API's allowed origins, which
	// every participant signature and login assertion names.
	SigningOrigin string
	// SeedSecretPath is SEED_SECRET_PATH, the file the Secrets Store CSI
	// driver mounts the environment's seed secret at.
	SeedSecretPath string
	// ResultsBucket is RESULTS_BUCKET, the S3 bucket holding Comparanda's
	// result archives, in AWS_REGION; both unset where the worker reads none.
	ResultsBucket, ResultsRegion string
}

// environments maps ENVIRONMENT's values to the proto's.
var environments = map[string]pb.Environment{
	"staging":    pb.Environment_ENVIRONMENT_STAGING,
	"production": pb.Environment_ENVIRONMENT_PRODUCTION,
}

// EnvironmentName is the name ENVIRONMENT spells e with.
func EnvironmentName(e pb.Environment) string {
	return strings.ToLower(strings.TrimPrefix(e.String(), "ENVIRONMENT_"))
}

// LoadConfig reads the worker's environment through getenv (os.Getenv), and
// refuses one that is incomplete or names a namespace of another environment.
func LoadConfig(getenv func(string) string) (*Config, error) {
	r := env.New(getenv)
	c := &Config{
		Temporal:           r.Temporal(),
		HealthCheckAddress: r.HealthCheckAddress(),
		APIURL:             r.Required("API_URL"),
		SigningOrigin:      r.Required("SIGNING_ORIGIN"),
		SeedSecretPath:     r.Required("SEED_SECRET_PATH"),
		ResultsBucket:      r.Optional("RESULTS_BUCKET"),
		ResultsRegion:      r.Optional("AWS_REGION"),
	}
	name := r.Optional("ENVIRONMENT")
	environment, ok := environments[name]
	if !ok {
		r.Fail("ENVIRONMENT", fmt.Errorf("is %q, want staging or production", name))
	}
	c.Environment = environment
	if ok && c.Temporal.Namespace != "" {
		if want := "app-" + EnvironmentName(environment); c.Temporal.Namespace != want {
			r.Fail("TEMPORAL_NAMESPACE", fmt.Errorf("is %q, and a %s worker serves %q", c.Temporal.Namespace, EnvironmentName(environment), want))
		}
	}
	if (c.ResultsBucket == "") != (c.ResultsRegion == "") {
		r.Fail("RESULTS_BUCKET", errors.New("and AWS_REGION are set together or not at all"))
	}
	if err := r.Err(); err != nil {
		return nil, err
	}
	return c, nil
}
