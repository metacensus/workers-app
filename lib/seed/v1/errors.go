package seed

import (
	"errors"

	"go.temporal.io/sdk/temporal"
)

// The application error types seed.v1's activities and workflows fail with,
// as the Seed service's comment in proto/seed/v1/seed.proto names them. All
// but Unavailable are non-retryable: retrying cannot change the answer.
const (
	ErrTypeWrongEnvironment = "Seed.WrongEnvironment"
	ErrTypeUnknownDataset   = "Seed.UnknownDataset"
	ErrTypeUnknownKey       = "Seed.UnknownKey"
	ErrTypeInvalid          = "Seed.Invalid"
	ErrTypeConflict         = "Seed.Conflict"
	ErrTypeUnavailable      = "Seed.Unavailable"
)

// The kinds of failure the API client and the dataset reader report; each
// maps to one application error type in activityError.
var (
	// ErrUnknownDataset is a version the worker holds no datasets/<version>/ for.
	ErrUnknownDataset = errors.New("unknown dataset")
	// ErrUnknownKey is a key the dataset does not hold.
	ErrUnknownKey = errors.New("unknown key")
	// ErrInvalid is the API's 400 or 422: the request cannot be satisfied.
	ErrInvalid = errors.New("invalid request")
	// ErrUnauthenticated is the API's 401.
	ErrUnauthenticated = errors.New("unauthenticated")
	// ErrNotFound is the API's 404.
	ErrNotFound = errors.New("not found")
	// ErrConflict is the API's 409.
	ErrConflict = errors.New("conflict")
	// ErrUnavailable is a 5xx, or no answer at all.
	ErrUnavailable = errors.New("unavailable")
)

// activityError turns err into the application error a workflow sees: its
// type from the kind it wraps, retryable only when the API was unavailable.
// An error of no known kind is retryable, as Temporal treats any error.
func activityError(err error) error {
	if err == nil {
		return nil
	}
	nonRetryable := func(t string) error {
		return temporal.NewNonRetryableApplicationError(err.Error(), t, err)
	}
	switch {
	case errors.Is(err, ErrUnknownDataset):
		return nonRetryable(ErrTypeUnknownDataset)
	case errors.Is(err, ErrUnknownKey):
		return nonRetryable(ErrTypeUnknownKey)
	case errors.Is(err, ErrInvalid), errors.Is(err, ErrNotFound), errors.Is(err, ErrUnauthenticated):
		return nonRetryable(ErrTypeInvalid)
	case errors.Is(err, ErrConflict):
		return nonRetryable(ErrTypeConflict)
	case errors.Is(err, ErrUnavailable):
		return temporal.NewApplicationErrorWithCause(err.Error(), ErrTypeUnavailable, err)
	default:
		return err
	}
}
