package main

import (
	"time"

	"github.com/evesfect/cfas/cfas/internal/monitor"
)

func mockTimeline() monitor.TimelineView {
	return monitor.NewTimelineView(mockSnapshot())
}

const (
	compileStart  = 125
	editorStart   = 143
	questionStart = 168
)

func mockTime(seconds int) time.Time {
	start := time.Date(2026, 12, 6, 6, 0, 0, 0, time.Local)
	return start.Add(time.Duration(seconds) * time.Second)
}

func mockSnapshot() monitor.Snapshot {
	span := func(first, last int, kind, label, detail string) monitor.Span {
		s := monitor.Span{Start: mockTime(first), Kind: kind, Label: label, Detail: detail}
		if last > 0 {
			s.End = mockTime(last)
		}
		return s
	}
	compile := span(compileStart, editorStart, "build", "compile", "Round 07 · compile passed")
	turn := span(editorStart, 0, "test", "testing", joshy.name+" · "+joshy.task+" · "+joshy.title)
	return monitor.Snapshot{
		Now: mockTime(240), Phases: []monitor.Span{compile, turn},
		Timeline: []monitor.Lane{
			{Name: lilly.name, Kind: lilly.kind, Spans: []monitor.Span{
				span(0, questionStart, "work", "work", lilly.task+" · "+lilly.title),
				span(questionStart, 0, "approval", "question", lilly.task+" · "+ditherQuestion),
			}},
			{Name: joshy.name, Kind: joshy.kind, Spans: []monitor.Span{
				span(8, 94, "work", "work", joshy.task+" · "+joshy.title),
				span(94, compileStart, "wait", "wait", joshy.task+" · Waiting for compile"),
				compile, turn,
			}},
			{Name: eve.name, Kind: eve.kind, Spans: []monitor.Span{
				span(26, 110, "work", "work", eve.task+" · "+eve.title),
				span(110, compileStart, "wait", "wait", eve.task+" · Waiting for compile"),
				compile, span(editorStart, 0, "wait", "wait", eve.task+" · Waiting for Editor"),
			}},
			{Name: iris.name, Kind: iris.kind, Spans: []monitor.Span{span(15, 0, "work", "work", iris.task+" · "+iris.title)}},
		},
	}
}
