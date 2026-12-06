package monitor

// TimelineView renders and navigates a fixed snapshot using the monitor timeline.
type TimelineView struct {
	model monitorModel
}

// NewTimelineView uses the same initial time window as the live monitor.
func NewTimelineView(snapshot Snapshot) TimelineView {
	m := newMonitor("timeline", nil)
	m.snapshot = snapshot
	return TimelineView{model: m}
}

// Move handles the timeline's zoom, inspection, and clear keys.
func (v *TimelineView) Move(key string) {
	if key == "esc" {
		v.model.inspecting, v.model.focus = false, monitorSpanKey{}
		return
	}
	v.model.moveTimeline(key)
}

// Rows renders the timeline within the requested terminal dimensions.
func (v TimelineView) Rows(width, height int) []string {
	if width <= 0 || height <= 0 {
		return nil
	}
	return v.model.timelineRows(width, height, "TIMELINE")
}
