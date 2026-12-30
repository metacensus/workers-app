package main

import (
	"testing"

	"go.uber.org/fx"

	"github.com/metacensus/library-api/go/kit/env"

	pb "github.com/metacensus/workers-app/gen/seed/v1"
	"github.com/metacensus/workers-app/lib/workers"
)

// TestApp_Validate holds the worker's graph whole: every constructor's
// parameters are provided and every invoke resolves, without running any.
func TestApp_Validate(t *testing.T) {
	tests := []struct {
		name string
		cfg  *workers.Config
	}{
		{name: "success - staging", cfg: &workers.Config{Environment: pb.Environment_ENVIRONMENT_STAGING, Temporal: env.Temporal{Namespace: "app-staging"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := fx.ValidateApp(app(tt.cfg)); err != nil {
				t.Fatalf("ValidateApp: %v", err)
			}
		})
	}
}
