package probe

import "io"

type processSpec struct {
	Command string
	Args    []string
	Env     []string
	Dir     string
}

// ownedProcess is a directly launched process whose Close also stops its
// descendants. On Unix, those that left the process group are not reached.
// Implementations must make Close bounded and idempotent.
type ownedProcess interface {
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	Stderr() io.ReadCloser
	Close() error
}

type processStarter func(processSpec) (ownedProcess, error)

type processCleanupError struct {
	err error
}

func (e *processCleanupError) Error() string { return e.err.Error() }

func (e *processCleanupError) Unwrap() error { return e.err }
