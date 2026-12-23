//go:build !darwin

package preflight

import "os"

// The directory safety checks depend on Darwin mount and dataless flags.
func AnalyzeDirectory(path string) (Plan, error) {
	if os.Geteuid() == 0 {
		return Plan{}, ErrUnsafeRoot
	}
	return Plan{}, ErrUnsupported
}
