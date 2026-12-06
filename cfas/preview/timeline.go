package main

import (
	"time"

	"github.com/evesfect/cfas/cfas/internal/monitor"
)

func mockTimeline() monitor.TimelineView {
	return monitor.NewTimelineView(mockSnapshot())
}

func mockSnapshot() monitor.Snapshot {
	start := time.Date(2026, 12, 6, 6, 0, 0, 0, time.Local)
	at := func(seconds int) time.Time { return start.Add(time.Duration(seconds) * time.Second) }
	span := func(first, last int, kind, label, detail string) monitor.Span {
		s := monitor.Span{Start: at(first), Kind: kind, Label: label, Detail: detail}
		if last > 0 {
			s.End = at(last)
		}
		return s
	}
	compile := span(125, 143, "build", "compile", "Round 07 · compile passed")
	turn := span(143, 0, "test", "testing", "Rowan · T-135 · Player camera")
	return monitor.Snapshot{
		Now: at(240), Phases: []monitor.Span{compile, turn},
		Timeline: []monitor.Lane{
			{Name: "Nova", Spans: []monitor.Span{span(0, 0, "work", "work", "T-148 · Editing import settings")}},
			{Name: "Rowan", Spans: []monitor.Span{span(8, 94, "work", "work", "T-135 · Player camera"), span(94, 125, "wait", "wait", "T-135 · Waiting for compile"), compile, turn}},
			{Name: "Iris", Spans: []monitor.Span{span(26, 110, "work", "work", "T-137 · Pickup effects"), span(110, 125, "wait", "wait", "T-137 · Waiting for compile"), compile, span(143, 0, "wait", "wait", "T-137 · Waiting for Editor")}},
			{Name: "Mika", Spans: []monitor.Span{span(15, 168, "work", "work", "T-142 · Scene ownership"), span(168, 0, "approval", "question", "T-142 · Which scene owns the pickup?")}},
		},
	}
}
