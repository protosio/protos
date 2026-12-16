//go:build !linux

package hostinit

import "context"

// CommitBootIfManaged is a no-op on non-Linux hosts.
func CommitBootIfManaged(_ context.Context, _ string) (bool, string, error) {
	return false, "", nil
}
