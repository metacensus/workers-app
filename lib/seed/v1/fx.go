package seed

import (
	"go.temporal.io/sdk/worker"
	"go.uber.org/fx"

	pb "github.com/metacensus/workers-app/gen/seed/v1"
)

// Module provides the Activities and Workflows. The consumer provides the
// ActivitiesConfig and the pb.Environment the worker serves, so a worker
// cannot register either without the identity it acts as.
var Module = fx.Module("seed", fx.Provide(NewActivities, NewWorkflows))

// RegisterActivities registers seed.v1's activities on the worker.
func RegisterActivities(w worker.ActivityRegistry, a *Activities) {
	pb.RegisterSeedActivities(w, a)
}

// RegisterWorkflows registers seed.v1's workflows on the worker.
func RegisterWorkflows(w worker.WorkflowRegistry, wf *Workflows) {
	pb.RegisterSeedWorkflows(w, wf)
}
