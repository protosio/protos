package hostinit

// HostOSStatus reports the live Protos Linux Server slot, OS version, and
// A/B boot commit state queried from PID 1 (protos-init) over /run/protos-init.sock.
// When Managed is false, the current host is not running under protos-init
// (for example, a macOS workstation or a non-Protos Linux test host).
type HostOSStatus struct {
	Managed        bool
	ActiveSlot     string
	InactiveSlot   string
	OSVersion      string
	VerityRootHash string
	BootCommitted  bool
	BootEntryName  string
}
