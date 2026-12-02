package scope

import "testing"

func TestConflict(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		a, b Entry
		want bool
	}{
		{"write/write overlapping", Entry{"Assets/Game/**", Write}, Entry{"Assets/Game/UI/**", Write}, true},
		{"write/write disjoint", Entry{"Assets/UI/**", Write}, Entry{"Assets/UIExtra/**", Write}, false},
		{"exclusive/write overlapping", Entry{"Assets/Scenes/Match.unity", Exclusive}, Entry{"Assets/Scenes/**", Write}, true},
		{"exclusive/exclusive same file", Entry{"Assets/Scenes/Match.unity", Exclusive}, Entry{"Assets/Scenes/Match.unity", Exclusive}, true},
		{"read/write overlapping", Entry{"Assets/Game/**", Read}, Entry{"Assets/Game/UI/**", Write}, false},
		{"read/exclusive overlapping", Entry{"Assets/Scenes/**", Read}, Entry{"Assets/Scenes/Match.unity", Exclusive}, false},
		{"prefix without separator is conservative", Entry{"Assets/UI*", Write}, Entry{"Assets/UIExtra/Menu.cs", Write}, true},
		{"case-insensitive", Entry{"assets/ui/**", Write}, Entry{"Assets/UI/Menu.cs", Write}, true},
		{"backslashes", Entry{`Assets\UI\**`, Write}, Entry{"Assets/UI/Menu.cs", Write}, true},
	} {
		if got := Conflict(tc.a, tc.b); got != tc.want {
			t.Errorf("%s: Conflict = %v, want %v", tc.name, got, tc.want)
		}
		if got := Conflict(tc.b, tc.a); got != tc.want {
			t.Errorf("%s (swapped): Conflict = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestModeFollowsExclusivePatterns(t *testing.T) {
	t.Parallel()
	exclusive := []string{"**/*.unity", "ProjectSettings/**"}
	for _, tc := range []struct {
		glob      string
		requested Mode
		want      Mode
	}{
		{"Assets/Scenes/Match.unity", Write, Exclusive},
		{"ProjectSettings/TagManager.asset", Write, Exclusive},
		{"Assets/Game/UI/**", Write, Write},
		{"Assets/Scenes/Match.unity", Read, Read},
	} {
		if got := ModeFor(tc.glob, tc.requested, exclusive); got != tc.want {
			t.Errorf("ModeFor(%q, %s) = %s, want %s", tc.glob, tc.requested, got, tc.want)
		}
	}
}

func TestContains(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		glob, path string
		want       bool
	}{
		{"Assets/UI/**", "Assets/UI/Menu.cs", true},
		{"Assets/UI/**", "Assets/UI/Menu.cs.meta", true},
		{"Assets/Scenes/Match.unity", "Assets/Scenes/Match.unity.meta", true},
		{"Assets/UI/**", "Assets/Game/Menu.cs", false},
		{"Assets/UI/**", `assets\ui\menu.cs`, true},
	} {
		if got := Contains(tc.glob, tc.path); got != tc.want {
			t.Errorf("Contains(%q, %q) = %v, want %v", tc.glob, tc.path, got, tc.want)
		}
	}
}

func TestBlockingHold(t *testing.T) {
	t.Parallel()
	holds := []Hold{{ID: "H1", Paths: []string{"Assets/**"}, Exempt: []string{"T12", "T14"}}}
	for _, tc := range []struct {
		name, path, owner string
		blocked           bool
	}{
		{"exempt owner", "Assets/Combat/Hit.cs", "T14", false},
		{"owner not exempt", "Assets/UI/Menu.cs", "T20", true},
		{"no owner while held", "Assets/Other/File.cs", "", true},
		{"outside the hold", "AgentScripts/12/Setup.cs", "T20", false},
	} {
		_, blocked := Blocking(tc.path, tc.owner, holds)
		if blocked != tc.blocked {
			t.Errorf("%s: blocked = %v, want %v", tc.name, blocked, tc.blocked)
		}
	}
}
