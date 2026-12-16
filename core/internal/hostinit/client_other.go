//go:build !linux

package hostinit

import "context"

// CommitBootIfManaged is a no-op on non-Linux hosts.
func CommitBootIfManaged(_ context.Context, _ string) (bool, string, error) {
	return false, "", nil
}

// QueryHostOSStatusIfManaged reports an unmanaged host on non-Linux platforms.
func QueryHostOSStatusIfManaged(_ context.Context) (HostOSStatus, error) {
	return HostOSStatus{Managed: false}, nil
}

// RequestRebootIfManaged is a no-op on non-Linux hosts.
func RequestRebootIfManaged(_ context.Context, _ string) error {
	return nil
}
