// Package workers is what every worker of the App namespaces shares: its
// configuration from the environment, its Temporal client, its healthcheck
// and its lifecycle.
package workers

import (
	"errors"
	"fmt"
	"strings"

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
	// TemporalAddress is TEMPORAL_ADDRESS, the frontend's host:port.
	TemporalAddress string
	// TemporalNamespace is TEMPORAL_NAMESPACE, which must be app-<environment>:
	// the namespace the client certificate's CN maps to.
	TemporalNamespace string
	// The TEMPORAL_TLS_* paths: all three, or none for a plaintext dial.
	TLSCAPath, TLSCertPath, TLSKeyPath string
	// TLSServerName is TEMPORAL_TLS_SERVER_NAME, the frontend certificate's name.
	TLSServerName string
	// HealthCheckAddress is HEALTH_CHECK_ADDRESS, ":8081" unless set.
	HealthCheckAddress string
	// APIURL is API_URL, the environment's API origin, reached in-cluster.
	APIURL string
	// SigningOrigin is SIGNING_ORIGIN, one of the API's allowed origins, which
	// every participant signature names.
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
	or := func(name, def string) string {
		if v := getenv(name); v != "" {
			return v
		}
		return def
	}
	c := &Config{
		TemporalAddress:    getenv("TEMPORAL_ADDRESS"),
		TemporalNamespace:  getenv("TEMPORAL_NAMESPACE"),
		TLSCAPath:          getenv("TEMPORAL_TLS_CA_PATH"),
		TLSCertPath:        getenv("TEMPORAL_TLS_CERT_PATH"),
		TLSKeyPath:         getenv("TEMPORAL_TLS_KEY_PATH"),
		TLSServerName:      getenv("TEMPORAL_TLS_SERVER_NAME"),
		HealthCheckAddress: or("HEALTH_CHECK_ADDRESS", ":8081"),
		APIURL:             getenv("API_URL"),
		SigningOrigin:      getenv("SIGNING_ORIGIN"),
		SeedSecretPath:     getenv("SEED_SECRET_PATH"),
		ResultsBucket:      getenv("RESULTS_BUCKET"),
		ResultsRegion:      getenv("AWS_REGION"),
	}
	var errs []error
	env, ok := environments[getenv("ENVIRONMENT")]
	if !ok {
		errs = append(errs, fmt.Errorf("ENVIRONMENT is %q, want staging or production", getenv("ENVIRONMENT")))
	}
	c.Environment = env
	for _, required := range []string{"TEMPORAL_ADDRESS", "API_URL", "SIGNING_ORIGIN", "SEED_SECRET_PATH"} {
		if getenv(required) == "" {
			errs = append(errs, fmt.Errorf("%s is unset", required))
		}
	}
	if ok {
		if want := "app-" + EnvironmentName(env); c.TemporalNamespace != want {
			errs = append(errs, fmt.Errorf("TEMPORAL_NAMESPACE is %q, and a %s worker serves %q", c.TemporalNamespace, EnvironmentName(env), want))
		}
	}
	set := 0
	for _, p := range []string{c.TLSCAPath, c.TLSCertPath, c.TLSKeyPath} {
		if p != "" {
			set++
		}
	}
	if set != 0 && set != 3 {
		errs = append(errs, errors.New("TEMPORAL_TLS_CA_PATH, TEMPORAL_TLS_CERT_PATH and TEMPORAL_TLS_KEY_PATH are set together or not at all"))
	}
	if (c.ResultsBucket == "") != (c.ResultsRegion == "") {
		errs = append(errs, errors.New("RESULTS_BUCKET and AWS_REGION are set together or not at all"))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return c, nil
}
