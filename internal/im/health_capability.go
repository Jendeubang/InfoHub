package im

import "time"

// ConnectionStatusProvider is an OPTIONAL capability an Adapter may implement
// to expose live connection health. Used by ConnectionMonitor (T-04).
//
// Adapters that don't maintain a persistent connection (webhook mode) simply
// don't implement it and are skipped by the monitor.
type ConnectionStatusProvider interface {
	// ConnectionStatus reports whether the underlying connection is healthy,
	// the last time health was observed, and a short human-readable detail.
	ConnectionStatus() (connected bool, lastSeen time.Time, detail string)
}
