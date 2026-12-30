package api

import "time"

// SetOnPushShutdownGrace changes how long OnPush may run after shutdown
// began, so tests do not wait the real 5 seconds. Call it before OnPush.
func (t *TransportAdapter) SetOnPushShutdownGrace(d time.Duration) {
	t.onPushShutdownGrace = d
}
