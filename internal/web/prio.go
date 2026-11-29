package web

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"time"

	"github.com/timoangerer-9elf26/9elf26-jira-stats/internal/store"
)

// Bump when existing Prio JavaScript cannot handle the new agenda markup.
const prioAgendaRevision = "2"
const prioAgendaRevisionHeader = "X-Prio-Agenda-Revision"

// prioRow is one row of the Prio table: the issue's display fields plus a
// resolved Jira link. Href is empty when no Jira base URL is configured, so the
// name renders unlinked rather than as a broken link — matching the board card.
type prioRow struct {
	SelectHref   string
	CreatedAt    time.Time
	CreatedLabel string
	Markers      []prioMarker
	Key          string
	Type         string // Epic, Task, Bug or Story (drives the shared type badge)
	Summary      string
	Status       string       // plain status text
	Priority     string       // Jira level: Highest…Lowest ("" when the issue carries none)
	Icon         priorityIcon // the level's icon; zero when Priority is unknown/empty
	Href         string       // "<base>/browse/<KEY>", or "" when unconfigured
	// Labels are the issue's Jira labels, in Jira's order; empty when it carries
	// none, in which case the Labels cell renders empty. Kept as separate strings
	// rather than one joined display string so a label stays individually
	// matchable.
	Labels []string
	// Editable makes the priority cell an interactive write-back control (#212):
	// a popover of the five levels, each posting /prio/priority. The Prio table
	// is the sole surface that sets it, so the same partial stays read-only
	// display anywhere else — the gate the board card's Editable puts on the
	// estimate pill.
	Editable bool
	// Edited marks the row a just-landed priority write changed, so the response
	// can highlight where the row moved to. Per-response only; never persisted.
	Edited bool

	EpicReviewNote string
	// Error is the inline message a failed priority write leaves on this row
	// ("" when none). The row itself is unmoved, since the priority did not change.
	Error string
}

// prioEdit is the outcome of a priority write the panel render reports on:
// which row it targeted and, on failure, the inline message. The zero value
// means "no edit in this response" (plain GET renders).
type prioEdit struct {
	Key   string
	Error string
}

// prioView is the /prio page model: the projection's issues that survive the
// Prio filters, as a flat table sorted priority Highest→Lowest (ties by key).
// Filters carries the resolved filter registry so the chrome can render its
// controls and re-emit their params.
type prioView struct {
	Rows    []prioRow
	Filters []prioFilter
	// Empty is true when no row renders; NoMatch distinguishes the two reasons —
	// the filters hid everything (true) vs the projection itself is empty (false).
	Empty   bool
	NoMatch bool
}

// handlePrio renders the full standalone Prio page.
func (s *Server) handlePrio(w http.ResponseWriter, r *http.Request) {
	w.Header().Add("Vary", "HX-Boosted, HX-Trigger, "+prioAgendaRevisionHeader)
	if r.Header.Get("HX-Boosted") == "true" && r.Header.Get("HX-History-Restore-Request") != "true" {
		q, ctx := r.URL.Query(), r.Context()
		if !legacyPrio(q) && redirectStalePrioAgenda(w, r, prioAgendaParams(q)) {
			return
		}
		trigger := r.Header.Get("HX-Trigger")
		name := "prio-boosted"
		if trigger == "prio-cutoff-form" {
			name = "prio-boosted-replace"
		}
		if (trigger == "prio-filter-controls" || trigger == "prio-level-controls" || trigger == "prio-cutoff-form") &&
			jiraIssueID.MatchString(q.Get("preset")) {
			// An interactive filter change already has results on screen. Keep
			// them visible while Jira runs, then swap in the finished response.
			ctx = context.WithValue(ctx, prioPresetLoadKey{}, prioPresetLoad{})
		}
		s.renderPrioWith(w, ctx, q, name, prioEdit{})
		return
	}
	s.renderPrio(w, r, "prio.html")
}

func redirectStalePrioAgenda(w http.ResponseWriter, r *http.Request, q url.Values) bool {
	if r.Header.Get(prioAgendaRevisionHeader) == prioAgendaRevision {
		return false
	}
	destination := url.URL{Path: "/prio", RawQuery: q.Encode()}
	if r.Header.Get("HX-Trigger") == "prio-filter-controls" {
		destination.Fragment = "prio-filter-controls"
	}
	// A full navigation loads the matching script while keeping the user's choice.
	w.Header().Set("HX-Redirect", destination.String())
	return true
}

// handlePrioResults renders the Prio panel fragment (the HTMX swap target), so a
// later filter change can re-render the chrome and the table together without a
// full-page reload. Mirrors /board/results.
func (s *Server) handlePrioResults(w http.ResponseWriter, r *http.Request) {
	s.renderPrio(w, r, "prio-panel")
}

func (s *Server) renderPrio(w http.ResponseWriter, r *http.Request, name string) {
	s.renderPrioWith(w, r.Context(), r.URL.Query(), name, prioEdit{})
}

// renderPrioWith renders the named Prio template for the filter params q,
// annotating the rows with the outcome of a priority edit (if any).
func (s *Server) renderPrioWith(w http.ResponseWriter, ctx context.Context, q url.Values, name string, edit prioEdit) {
	var view any
	var err error
	if legacyPrio(q) {
		view, err = s.prioView(q, edit)
		if name == "prio-boosted" || name == "prio-boosted-replace" {
			name = "prio-panel"
		}
	} else {
		agenda, agendaErr := s.prioAgenda(ctx, q, edit)
		view, err = agenda, agendaErr
		if name == "prio-boosted-replace" && err == nil {
			w.Header().Set("HX-Replace-Url", agenda.CanonicalHref)
		} else if name == "prio-boosted" && err == nil {
			w.Header().Set("HX-Push-Url", agenda.CanonicalHref)
		}
		if name == "prio-panel" || name == "prio-boosted" || name == "prio-boosted-replace" {
			name = "prio-agenda"
		} else if name != "prio-agenda-content" {
			name = "prio-agenda.html"
		}
	}
	if err != nil {
		s.renderError(w)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.templates.ExecuteTemplate(w, name, view); err != nil {
		http.Error(w, "failed to render page", http.StatusInternalServerError)
	}
}

// legacyPrio keeps existing status and toggle bookmarks usable.
func legacyPrio(q url.Values) bool {
	return q.Has("legacy") || (!q.Has("step") && !q.Has("preset") &&
		(q.Has(statusParam) || q.Has(nonTechnicalParam) || q.Has(noParentParam)))
}

// prioView reads the whole projection, drops the rows the active filters (q)
// hide, and maps the rest to table rows. edit marks the row a priority write
// just targeted: highlighted when the write landed, carrying the inline error
// when it did not. Every row renders editable — the Prio table is the one
// surface the priority is editable on.
func (s *Server) prioView(q url.Values, edit prioEdit) (prioView, error) {
	issues, err := s.rollups.PrioIssues()
	if err != nil {
		return prioView{}, err
	}
	filters := prioFilters(q)
	rows := make([]prioRow, 0, len(issues))
	for _, issue := range issues {
		if !keepPrioIssue(filters, issue) {
			continue // hidden by a filter
		}
		rows = append(rows, s.makePrioRow(issue, edit))
	}
	sortByPriority(rows)
	return prioView{
		Rows:    rows,
		Filters: filters,
		Empty:   len(rows) == 0,
		NoMatch: len(rows) == 0 && len(issues) > 0,
	}, nil
}

func (s *Server) makePrioRow(issue store.PrioIssue, edit prioEdit) prioRow {
	row := prioRow{
		Key:       issue.Key,
		Type:      issue.Type,
		Summary:   issue.Summary,
		Status:    issue.Status,
		Priority:  issue.Priority,
		Icon:      priorityIconFor(issue.Priority),
		Href:      s.jiraIssueURL(issue.Key),
		Labels:    issue.Labels,
		Editable:  true,
		CreatedAt: issue.CreatedAt,
	}
	if !issue.CreatedAt.IsZero() {
		row.CreatedLabel = issue.CreatedAt.In(s.prioLocation).Format("02.01.2006")
	}
	if issue.Key == edit.Key {
		row.Edited = edit.Error == ""
		row.Error = edit.Error
	}
	return row
}

// priorityIcon is how one priority level draws in the table: a stroke colour and
// the SVG path data for its chevrons, on a 14x14 viewBox. It only needs to
// RESEMBLE Jira's severity icon, not match it. The colour is a hex applied
// inline, matching the Board's epic pill (epicColorHex) — the committed
// stylesheet is built by scanning the templates only, so a Tailwind class named
// here would be stripped from it.
type priorityIcon struct {
	Color string // stroke colour, as a CSS hex
	Path  string // SVG path data (several chevrons ride in one path as sub-paths)
}

// priorityLevel is one of the five Jira levels as the Prio view draws it: Name
// is the Jira priority name (the value the priority edit writes back, #212),
// Slug the testid suffix of its menu choice, Icon its glyph.
type priorityLevel struct {
	Name string
	Slug string
	Icon priorityIcon
}

// priorityLevels is the ordered table of Jira's five priority levels as the Prio
// view draws them: most important first, so a level's index IS its sort rank,
// and each level's icon lives next to it. The names mirror jira.Priorities (the
// write whitelist) one-for-one, in order — a test keeps the two in step, so a
// level added or renamed there must be added here too, with its icon.
var priorityLevels = []priorityLevel{
	{"Highest", "highest", priorityIcon{Color: "#E11D48", Path: "M2 7l5-4 5 4M2 12l5-4 5 4"}},
	{"High", "high", priorityIcon{Color: "#F97316", Path: "M2 9.5l5-4 5 4"}},
	{"Medium", "medium", priorityIcon{Color: "#F59E0B", Path: "M2 5.5h10M2 9.5h10"}},
	{"Low", "low", priorityIcon{Color: "#0EA5E9", Path: "M2 4.5l5 4 5-4"}},
	{"Lowest", "lowest", priorityIcon{Color: "#38BDF8", Path: "M2 2l5 4 5-4M2 7l5 4 5-4"}},
}

// priorityRank orders the five levels most-important-first. An unknown or
// missing level (which DCAI issues do not have, but a row synced before priority
// joined the projection can) ranks last.
func priorityRank(priority string) int {
	for i, level := range priorityLevels {
		if level.Name == priority {
			return i
		}
	}
	return len(priorityLevels)
}

// priorityIconFor returns the level's glyph, or the zero icon (which the table
// renders as no glyph at all) for an unknown or missing level.
func priorityIconFor(priority string) priorityIcon {
	for _, level := range priorityLevels {
		if level.Name == priority {
			return level.Icon
		}
	}
	return priorityIcon{}
}

// sortByPriority orders the Prio table Highest→Lowest, breaking ties by issue
// key so the list does not reshuffle between loads. Sorting lives here rather
// than in the store, mirroring how the Board filters in the web layer.
func sortByPriority(rows []prioRow) {
	sort.SliceStable(rows, func(i, j int) bool {
		ri, rj := priorityRank(rows[i].Priority), priorityRank(rows[j].Priority)
		if ri != rj {
			return ri < rj
		}
		return rows[i].Key < rows[j].Key
	})
}
