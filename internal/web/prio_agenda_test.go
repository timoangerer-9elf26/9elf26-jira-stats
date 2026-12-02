package web_test

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/timoangerer-9elf26/9elf26-jira-stats/internal/jira"
	"github.com/timoangerer-9elf26/9elf26-jira-stats/internal/web"
)

func TestPrioAgendaOpensAtOverviewWithBerlinFallback(t *testing.T) {
	now := time.Date(2026, time.November, 27, 16, 45, 0, 0, time.UTC)
	app := newTestAppWith(t, prioFixture(), now)
	body := get(t, app.URL+"/prio")

	assertOrder(t, body, "0 · Übersicht", "2 · Fertig", "3 · Neu", "4 · Backlog")
	if strings.Contains(body, `data-prio-step="epic-check"`) {
		t.Error("the agenda should skip an empty Epic-Prüfung")
	}
	if !strings.Contains(body, `step=done" data-prio-next>Zur Besprechung`) {
		t.Error("the overview should advance directly to Fertig")
	}
	for _, want := range []string{`value="2026-11-20T17:45"`, "Stichtag", "Keiner", "Nur Epics", "Meeting abschließen"} {
		if !strings.Contains(body, want) {
			t.Errorf("overview missing %q", want)
		}
	}

	empty := get(t, app.URL+"/prio?step=epic-check")
	if !strings.Contains(empty, "Keine Epics zur Prüfung") {
		t.Error("Epic-Prüfung needs an explicit empty state")
	}
}

func TestPrioMeetingCompletionDeduplicatesWindowAndSurvivesReset(t *testing.T) {
	now := time.Date(2026, time.November, 27, 16, 45, 31, 0, time.UTC)
	fixture := prioFixture()
	app := newTestAppWith(t, fixture, now, web.WithFakeJira(fixture))

	page := get(t, app.URL+"/prio?cutoff=2026-11-23T11:30")
	assertOrder(t, page, "Zusammenfassung", "Abschließen und Stichtag setzen")
	if !strings.Contains(page, `name="meeting-window" value="0"`) {
		t.Fatal("the first meeting must use a common completion window")
	}

	form := url.Values{"meeting-window": {"0"}, "cutoff": {"2026-11-23T11:30"}}
	codes := make(chan int, 2)
	for range 2 {
		go func() {
			resp, err := noRedirectClient().PostForm(app.URL+"/prio/meeting/complete", form)
			if err != nil {
				codes <- 0
				return
			}
			resp.Body.Close()
			codes <- resp.StatusCode
		}()
	}
	for range 2 {
		if code := <-codes; code != http.StatusSeeOther {
			t.Errorf("meeting completion status = %d, want 303", code)
		}
	}

	if err := app.Store.Reset(); err != nil {
		t.Fatal(err)
	}
	page = get(t, app.URL+"/prio")
	for _, want := range []string{`datetime="2026-11-27T16:45:31Z"`, `value="2026-11-27T17:45"`, `name="meeting-window" value="1"`, "jira-stats-fake"} {
		if !strings.Contains(page, want) {
			t.Errorf("the one completed meeting is missing %q after reset", want)
		}
	}
}

func TestPrioMeetingCompletionRequiresJiraIdentity(t *testing.T) {
	app := newTestApp(t, prioFixture())
	code, _ := postForm(t, app.URL+"/prio/meeting/complete", url.Values{"meeting-window": {"0"}})
	if code != http.StatusUnauthorized {
		t.Errorf("meeting completion without an identity = %d, want 401", code)
	}
}

func TestPrioAgendaQueuesUseProjectHistoryAndCurrentBacklog(t *testing.T) {
	cutoff := time.Date(2026, time.November, 20, 10, 0, 0, 0, time.UTC)
	after := cutoff.Add(time.Hour)
	before := cutoff.Add(-time.Hour)
	enterDone := jira.ChangelogEntry{ID: "enter", Field: "status", From: "In Progress", To: "Ready for Release", Timestamp: after}
	fixture := &jira.FakeClient{Issues: []jira.Issue{
		{Key: "DCAI-1", Type: "Epic", Summary: "Reopened epic", Status: "In Progress", CreatedAt: before, Changelog: []jira.ChangelogEntry{
			enterDone, {ID: "reopen", Field: "status", From: "Ready for Release", To: "In Progress", Timestamp: after.Add(time.Minute)},
		}},
		{Key: "DCAI-2", Type: "Epic", Status: "Released / Deployed", Changelog: []jira.ChangelogEntry{
			{ID: "done-internal", Field: "status", From: "Ready for Release", To: "Released / Deployed", Timestamp: after},
		}},
		{Key: "DCAI-3", Type: "Epic", Status: "Ready for Release", Changelog: []jira.ChangelogEntry{
			{ID: "canceled", Field: "status", From: "Canceled", To: "Ready for Release", Timestamp: after},
		}},
		{Key: "DCAI-4", Type: "Task", Status: "Ready for Release", Changelog: []jira.ChangelogEntry{
			{ID: "task-done", Field: "status", From: "In Progress", To: "Ready for Release", Timestamp: after},
		}},
		{Key: "DCAI-5", Type: "Task", Status: "Triage", CreatedAt: after, Priority: "High"},
		{Key: "DCAI-6", Type: "Task", Status: "Ready To Do", CreatedAt: before, Priority: "Low"},
		{Key: "DCAI-7", Type: "Task", Status: "Canceled", CreatedAt: before.Add(-time.Hour), Priority: "Highest"},
	}}
	app := newTestApp(t, fixture)
	base := app.URL + "/prio?cutoff=2026-11-20T11:00&preset=all&level=all&step="
	for _, tc := range []struct {
		step string
		want []string
	}{
		{"done", []string{"DCAI-1", "DCAI-4"}},
		{"new", []string{"DCAI-5"}},
		{"backlog", []string{"DCAI-5", "DCAI-6"}},
		{"backlog&backlog-sort=age", []string{"DCAI-6", "DCAI-5"}},
	} {
		t.Run(tc.step, func(t *testing.T) {
			page := get(t, base+tc.step)
			if n := strings.Count(page, "data-prio-queue-key="); n != len(tc.want) {
				t.Fatalf("queue has %d tickets, want %v", n, tc.want)
			}
			for i, key := range tc.want {
				tc.want[i] = `data-prio-queue-key="` + key + `"`
			}
			assertOrder(t, page, tc.want...)
		})
	}
}

func TestPrioAgendaOverviewGroupsReopenedTicketsAndKeepsHistory(t *testing.T) {
	cutoff := time.Date(2026, time.October, 25, 0, 30, 0, 0, time.UTC) // First 02:30 in Berlin.
	summer := cutoff.Add(15 * time.Minute)
	winter := cutoff.Add(time.Hour)
	fixture := &jira.FakeClient{Issues: []jira.Issue{
		{Key: "DCAI-1", Type: "Task", Status: "Triage"},
		{Key: "DCAI-2", Type: "Epic", Status: "In Progress", Summary: "Reopened feature", CreatedAt: summer, Changelog: []jira.ChangelogEntry{
			{ID: "1", Field: "status", From: "In Progress", To: "Ready for Release", Timestamp: summer},
			{ID: "2", Field: "resolution", From: "", To: "Done", Timestamp: summer},
			{ID: "3", Field: "priority", From: "Medium", To: "High", Timestamp: summer},
			{ID: "4", Field: "priority", From: "High", To: "Medium", Timestamp: winter, Author: jira.Person{DisplayName: "Lea Hoffmann"}},
			{ID: "5", Field: "status", From: "Ready for Release", To: "In Progress", Timestamp: winter},
			{ID: "6", Field: "resolution", From: "Done", To: "", Timestamp: winter},
			{ID: "7", Field: "priority", From: "Lowest", To: "Low", Timestamp: cutoff},
		}},
		{Key: "DCAI-3", Type: "Task", Status: "Ready for Release", ResolvedAt: summer},
		{Key: "DCAI-4", Type: "Task", Status: "Canceled"},
	}}
	app := newTestApp(t, fixture)
	query := url.Values{
		"cutoff": {cutoff.Format(time.RFC3339)}, "ticket": {"DCAI-2"}, "preset": {"all"}, "level": {"all"},
	}
	page := get(t, app.URL+"/prio?"+query.Encode())

	assertOrder(t, page,
		`data-prio-group="planned"`, `data-key="DCAI-1"`,
		`data-prio-group="doing"`, `data-key="DCAI-2"`,
		`data-prio-group="done"`, `data-key="DCAI-3"`,
		`data-prio-group="other"`, `data-key="DCAI-4"`,
	)
	for _, want := range []string{
		`value="2026-10-25T02:30"`, "Neu", "Aufgelöst",
		`data-prio-marker="done">Fertig</span>`,
		"↑ Prio geändert · Mittel → Hoch", "↓ Prio geändert · Hoch → Mittel",
		"Änderungsverlauf seit Stichtag", "Lea Hoffmann", "25.10.2026 02:30",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("overview missing %q", want)
		}
	}
	if strings.Contains(page, "Niedrigste → Niedrig") {
		t.Error("change at the cutoff should be excluded")
	}
	assertOrder(t, page, "Änderungsverlauf seit Stichtag", "Ready for Release → In Progress</li>", "In Progress → Ready for Release</li>")

	query.Set("step", "done")
	agenda := get(t, app.URL+"/prio?"+query.Encode())
	const marker = `data-prio-marker="status">Status In Progress → In Progress</span>`
	for _, view := range []struct {
		name, body string
	}{{"overview and ticket panel", page}, {"agenda queue and ticket panel", agenda}} {
		if n := strings.Count(view.body, marker); n != 2 {
			t.Errorf("%s has %d directional status markers, want 2", view.name, n)
		}
	}
}

func TestPrioStatusMarkerUsesCurrentStatusWithIncompleteHistory(t *testing.T) {
	cutoff := time.Date(2026, time.November, 20, 10, 0, 0, 0, time.UTC)
	after := cutoff.Add(time.Hour)
	for _, tc := range []struct {
		name, current string
		changes       []jira.ChangelogEntry
		want          string
	}{
		{
			name: "single transition uses current status", current: "Review / Testing",
			changes: []jira.ChangelogEntry{
				{ID: "1", Field: "status", From: "Triage", To: "In Progress", Timestamp: cutoff},
				{ID: "2", Field: "status", From: "In Progress", To: "Ready To Do", Timestamp: after},
			},
			want: "Status In Progress → Review / Testing",
		},
		{
			name: "missing first source", current: "Review / Testing",
			changes: []jira.ChangelogEntry{
				{ID: "1", Field: "status", To: "Ready To Do", Timestamp: after},
				{ID: "2", Field: "status", From: "Ready To Do", To: "Review / Testing", Timestamp: after.Add(time.Minute)},
			},
			want: "Status geändert",
		},
		{
			name: "missing current status",
			changes: []jira.ChangelogEntry{
				{ID: "1", Field: "status", From: "In Progress", To: "Review / Testing", Timestamp: after},
			},
			want: "Status geändert",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newTestApp(t, &jira.FakeClient{Issues: []jira.Issue{
				{Key: "DCAI-1", Type: "Task", Status: tc.current, Changelog: tc.changes},
			}})
			page := get(t, app.URL+"/prio?"+url.Values{
				"cutoff": {cutoff.Format(time.RFC3339)}, "preset": {"all"}, "level": {"all"},
			}.Encode())
			if marker := `data-prio-marker="status">` + tc.want + "</span>"; !strings.Contains(page, marker) {
				t.Errorf("overview missing %q", marker)
			}
		})
	}
}

type agendaFilterJira struct{ *jira.FakeClient }

type backlogPlanningJira struct{ *jira.FakeClient }

func (backlogPlanningJira) PlanningPresets(context.Context) ([]jira.PlanningPreset, error) {
	return []jira.PlanningPreset{
		{ID: "10417", Name: "Planning (To Do) - Not Technical", JQL: "non-technical"},
		{ID: "10452", Name: "Planning (To Do) - Technical", JQL: "technical"},
	}, nil
}

func (backlogPlanningJira) SearchIssueKeys(_ context.Context, jql string) ([]string, error) {
	if jql == "technical" {
		return []string{"DCAI-2"}, nil
	}
	return []string{"DCAI-1", "DCAI-4"}, nil
}

func TestPrioBacklogMatchesPlanningToDoUnion(t *testing.T) {
	fixture := &jira.FakeClient{Issues: []jira.Issue{
		{Key: "DCAI-1", Type: "Epic", Status: "Triage"},
		{Key: "DCAI-2", Type: "Epic", Status: "Refinement", Labels: []string{"Technical"}},
		{Key: "DCAI-3", Type: "Epic", Status: "Ready To Do", ParentKey: "DCAI-99"},
		{Key: "DCAI-4", Type: "Task", Status: "Ready To Do"},
		{Key: "DCAI-5", Type: "Task", Status: "Ready To Do", ParentKey: "DCAI-1"},
		{Key: "DCAI-6", Type: "Epic", Status: "In Progress"},
	}}
	app := newTestAppWith(t, fixture, time.Now(), web.WithFakeJira(backlogPlanningJira{fixture}))
	keys := func(body string, attr string) []string {
		matches := regexp.MustCompile(attr+`="(DCAI-[0-9]+)"`).FindAllStringSubmatch(body, -1)
		out := make([]string, len(matches))
		for i, m := range matches {
			out[i] = m[1]
		}
		return out
	}
	for _, tc := range []struct {
		level string
		want  []string
	}{{"epic", []string{"DCAI-1", "DCAI-2"}}, {"unparented", []string{"DCAI-1", "DCAI-2", "DCAI-4"}}} {
		t.Run(tc.level, func(t *testing.T) {
			query := "level=" + tc.level
			backlog := get(t, app.URL+"/prio?step=backlog&"+query)
			var union []string
			for _, preset := range []string{"10417", "10452"} {
				overview := get(t, app.URL+"/prio/preset-results?step=overview&"+query+"&preset="+preset)
				union = append(union, keys(overview, "data-key")...)
			}
			slices.Sort(union)
			union = slices.Compact(union)
			if !slices.Equal(union, tc.want) {
				t.Fatalf("fixture Planning union = %v, want %v", union, tc.want)
			}
			got := keys(backlog, "data-prio-queue-key")
			slices.Sort(got)
			if !slices.Equal(got, union) {
				t.Errorf("Backlog %v differs from Planning union %v", got, union)
			}
		})
	}
}

func (agendaFilterJira) PlanningPresets(context.Context) ([]jira.PlanningPreset, error) {
	return []jira.PlanningPreset{
		{ID: "42", Name: "Planning (To Do)", Description: "Freigegebene Jira-Auswahl", JQL: "project = DCAI"},
		{ID: "10519", Name: "Planning Since Meeting", JQL: "project = DCAI"},
	}, nil
}

func (agendaFilterJira) SearchIssueKeys(context.Context, string) ([]string, error) {
	return []string{"DCAI-1", "DCAI-2", "DCAI-3", "DCAI-4", "DCAI-5", "DCAI-8", "DCAI-9"}, nil
}

func prioAgendaFilterFixture(cutoff time.Time) *jira.FakeClient {
	before, after := cutoff.Add(-time.Hour), cutoff.Add(time.Hour)
	done := func(id string) []jira.ChangelogEntry {
		return []jira.ChangelogEntry{{ID: id, Field: "status", From: "In Progress", To: "Ready for Release", Timestamp: after}}
	}
	technical := []string{"Technical"}
	return &jira.FakeClient{Issues: []jira.Issue{
		{Key: "DCAI-1", Type: "Epic", Status: "Triage", Labels: technical, CreatedAt: after},
		{Key: "DCAI-2", Type: "Epic", Status: "Triage", Labels: technical, CreatedAt: before, ParentKey: "DCAI-99"},
		{Key: "DCAI-3", Type: "Task", Status: "Triage", Labels: technical, CreatedAt: after},
		{Key: "DCAI-4", Type: "Epic", Status: "Ready for Release", Labels: technical, CreatedAt: before, Changelog: done("4")},
		{Key: "DCAI-5", Type: "Task", Status: "Ready for Release", Labels: technical, CreatedAt: before, Changelog: done("5")},
		{Key: "DCAI-6", Type: "Epic", Status: "Triage", Labels: technical, CreatedAt: after},
		{Key: "DCAI-7", Type: "Task", Status: "In Progress", ParentKey: "DCAI-6"},
		{Key: "DCAI-8", Type: "Task", Status: "Triage", Labels: technical, CreatedAt: after, ParentKey: "DCAI-6"},
		{Key: "DCAI-9", Type: "Task", Status: "Triage", CreatedAt: after},
	}}
}

func TestPrioAgendaNewIncludesOnlyCurrentlyOpenTickets(t *testing.T) {
	cutoff := time.Date(2026, time.November, 20, 10, 0, 0, 0, time.UTC)
	created := cutoff.Add(time.Minute)
	app := newTestAppWith(t, &jira.FakeClient{Issues: []jira.Issue{
		{Key: "DCAI-1", Type: "Epic", Status: "Triage", CreatedAt: created},
		{Key: "DCAI-2", Type: "Task", Status: "Refinement", CreatedAt: created},
		{Key: "DCAI-3", Type: "Epic", Status: "Ready to Do", CreatedAt: created},
		{Key: "DCAI-4", Type: "Task", Status: "In Progress", ParentKey: "DCAI-1", CreatedAt: created},
		{Key: "DCAI-5", Type: "Epic", Status: "Review / Testing", CreatedAt: created},
		{Key: "DCAI-6", Type: "Epic", Status: "DONE (This Sprint)", CreatedAt: created},
		{Key: "DCAI-7", Type: "Epic", Status: "Ready for release", CreatedAt: created},
		{Key: "DCAI-8", Type: "Task", Status: "Released / Deployed", CreatedAt: created},
		{Key: "DCAI-9", Type: "Epic", Status: "Canceled", CreatedAt: created},
		{Key: "DCAI-10", Type: "Epic", Status: "Triage", CreatedAt: cutoff.Add(-time.Minute)},
	}}, cutoff.AddDate(0, 0, 7))
	base := app.URL + "/prio?step=new&cutoff=" + url.QueryEscape(cutoff.Format(time.RFC3339))

	for _, tc := range []struct {
		level string
		want  []string
	}{
		{"epic", []string{"DCAI-1", "DCAI-3", "DCAI-5"}},
		{"unparented", []string{"DCAI-1", "DCAI-2", "DCAI-3", "DCAI-5"}},
		{"all", []string{"DCAI-1", "DCAI-2", "DCAI-3", "DCAI-4", "DCAI-5"}},
	} {
		t.Run(tc.level, func(t *testing.T) {
			page := get(t, base+"&level="+tc.level)
			matches := regexp.MustCompile(`data-prio-queue-key="([^"]+)"`).FindAllStringSubmatch(page, -1)
			var got []string
			for _, match := range matches {
				got = append(got, match[1])
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("Neu queue = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPrioAgendaFiltersComposeWithWorkflow(t *testing.T) {
	cutoff := time.Date(2026, time.November, 20, 10, 0, 0, 0, time.UTC)
	fixture := prioAgendaFilterFixture(cutoff)
	app := newTestAppWith(t, fixture, cutoff.AddDate(0, 0, 7), web.WithFakeJira(agendaFilterJira{fixture}))
	base := app.URL + "/prio?cutoff=" + url.QueryEscape(cutoff.Format(time.RFC3339))
	get(t, app.URL+"/prio/preset-results?preset=42")
	for _, tc := range []struct {
		name, query string
		want        []string
	}{
		{"default Done", "step=done", []string{"DCAI-4"}},
		{"default New", "step=new", []string{"DCAI-1", "DCAI-6"}},
		{"default Backlog", "step=backlog", []string{"DCAI-1", "DCAI-6"}},
		{"Backlog ignores Jira and since", "step=backlog&preset=42&period=since&level=unparented", []string{"DCAI-1", "DCAI-3", "DCAI-6", "DCAI-9"}},
		{"Backlog carries level", "step=backlog&level=unparented", []string{"DCAI-1", "DCAI-3", "DCAI-6", "DCAI-9"}},
		{"Fertig keeps its cutoff and transition", "step=done&preset=42&period=all&level=all", []string{"DCAI-4", "DCAI-5"}},
		{"Neu keeps creation cutoff", "step=new&preset=42&period=all&level=all", []string{"DCAI-1", "DCAI-3", "DCAI-6", "DCAI-8", "DCAI-9"}},
		{"Retired Technical parameters are ignored", "step=new&preset=42&tech=non-technical&non-technical=1&level=all", []string{"DCAI-1", "DCAI-3", "DCAI-6", "DCAI-8", "DCAI-9"}},
		{"old parent parameter", "step=new&preset=42&parent=1", []string{"DCAI-1", "DCAI-3", "DCAI-6", "DCAI-9"}},
		{"Epic check is project-wide", "step=epic-check&preset=42&period=since", []string{"DCAI-6"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := get(t, base+"&"+tc.query)
			if count := strings.Count(page, "data-prio-queue-key="); count != len(tc.want) {
				t.Fatalf("queue has %d tickets, want %v", count, tc.want)
			}
			for _, key := range tc.want {
				if !strings.Contains(page, `data-prio-queue-key="`+key+`"`) {
					t.Errorf("queue missing %s", key)
				}
			}
			if !strings.Contains(page, "data-prio-shared-controls") || strings.Contains(page, `name="period"`) || strings.Contains(page, `name="preset"`) {
				t.Error("focus steps should expose the shared controls only")
			}
		})
	}

	page := get(t, base+"&step=backlog&preset=42&period=since&tech=technical&level=unparented&ticket=DCAI-2")
	for _, want := range []string{
		`data-ticket="DCAI-1"`, `level=unparented&amp;step=overview`,
		`level=unparented&amp;step=backlog&amp;ticket=DCAI-3" data-prio-next`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("filtered agenda missing %q", want)
		}
	}
	if strings.Contains(page, "tech=technical") || strings.Contains(page, `name="tech"`) {
		t.Error("retired Technical filter should not propagate")
	}
	page = get(t, base+"&preset=42&period=since&tech=technical")
	if !strings.Contains(page, `value="42" data-description="Freigegebene Jira-Auswahl" selected`) {
		t.Error("the Jira preset should remain selected and show its description")
	}
	if !strings.Contains(page, `name="period" value="since" class="checkbox" data-prio-filter checked`) {
		t.Error("the cutoff checkbox should reflect the URL")
	}
	if strings.Contains(page, `id="prio-technical"`) || strings.Contains(page, "Filter anwenden") {
		t.Error("the retired overview controls should not render")
	}
	page = get(t, app.URL+"/prio/preset-picker")
	if strings.Contains(page, `value="10519"`) || !strings.Contains(page, `value="42"`) {
		t.Error("the picker must omit the retired meeting preset and retain the other Planning presets")
	}
	page = get(t, base+"&preset=10519")
	if !strings.Contains(page, `value="all" data-description="Tickets aus dem lokalen Jira-Abbild." selected`) {
		t.Error("the retired preset bookmark should use the local projection")
	}
}
