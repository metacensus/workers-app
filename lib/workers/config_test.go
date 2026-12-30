package workers_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pb "github.com/metacensus/workers-app/gen/seed/v1"
	"github.com/metacensus/workers-app/lib/workers"
)

// stagingEnv is a complete staging environment; a case overrides what differs.
func stagingEnv(overrides map[string]string) func(string) string {
	env := map[string]string{
		"ENVIRONMENT":          "staging",
		"TEMPORAL_ADDRESS":     "temporal-frontend.temporal:7233",
		"TEMPORAL_NAMESPACE":   "app-staging",
		"API_URL":              "http://api.app-staging.svc:8080",
		"SIGNING_ORIGIN":       "https://staging.metacensus.org",
		"SEED_SECRET_PATH":     "/mnt/seed/secret",
		"HEALTH_CHECK_ADDRESS": ":8081",
	}
	for k, v := range overrides {
		env[k] = v
	}
	return func(k string) string { return env[k] }
}

// mtlsEnv adds the three TLS paths, over a self-signed certificate written to
// the test's directory, to overrides.
func mtlsEnv(t *testing.T, overrides map[string]string) map[string]string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IsCA:         true,
		KeyUsage:     x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name, typ string, b []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: b}), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	crt := write("tls.crt", "CERTIFICATE", der)
	env := map[string]string{
		"TEMPORAL_TLS_CA_PATH":   crt,
		"TEMPORAL_TLS_CERT_PATH": crt,
		"TEMPORAL_TLS_KEY_PATH":  write("tls.key", "EC PRIVATE KEY", keyDER),
	}
	for k, v := range overrides {
		env[k] = v
	}
	return env
}

func TestLoadConfig(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr string
		check   func(t *testing.T, c *workers.Config)
	}{
		{name: "error - unknown environment", env: map[string]string{"ENVIRONMENT": "dev"}, wantErr: `ENVIRONMENT: "dev"`},
		{name: "error - required unset", env: map[string]string{"API_URL": "", "SEED_SECRET_PATH": ""}, wantErr: "API_URL is unset"},
		{name: "error - health check address unset", env: map[string]string{"HEALTH_CHECK_ADDRESS": ""}, wantErr: "HEALTH_CHECK_ADDRESS is unset"},
		{name: "error - namespace of another environment", env: map[string]string{"TEMPORAL_NAMESPACE": "app-production"}, wantErr: `a staging worker serves "app-staging"`},
		{name: "error - results bucket without its region", env: map[string]string{"RESULTS_BUCKET": "results"}, wantErr: "RESULTS_BUCKET and AWS_REGION: set together"},
		{
			name: "success - staging reading results",
			env:  map[string]string{"RESULTS_BUCKET": "results", "AWS_REGION": "us-east-2"},
			check: func(t *testing.T, c *workers.Config) {
				if c.ResultsBucket != "results" || c.ResultsRegion != "us-east-2" {
					t.Fatalf("got %+v", c)
				}
			},
		},
		{name: "error - partial TLS", env: map[string]string{"TEMPORAL_TLS_CERT_PATH": "/tls/tls.crt"}, wantErr: "set together or not at all"},
		{
			name: "success - staging",
			check: func(t *testing.T, c *workers.Config) {
				if c.Environment != pb.Environment_ENVIRONMENT_STAGING || c.HealthCheckAddress != ":8081" {
					t.Fatalf("got %+v", c)
				}
			},
		},
		{
			name: "success - production over mTLS",
			env: mtlsEnv(t, map[string]string{
				"ENVIRONMENT": "production", "TEMPORAL_NAMESPACE": "app-production",
			}),
			check: func(t *testing.T, c *workers.Config) {
				if c.Environment != pb.Environment_ENVIRONMENT_PRODUCTION || c.Temporal.TLS == nil {
					t.Fatalf("got %+v", c)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := workers.LoadConfig(stagingEnv(tt.env))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			tt.check(t, c)
		})
	}
}
