//go:build browser

package web_test

import (
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/timoangerer-9elf26/9elf26-jira-stats/internal/jira"
)

func TestPrioFilterResultsInBrowser(t *testing.T) {
	cutoff := time.Date(2026, time.November, 20, 10, 0, 0, 0, time.UTC)
	fixture := prioAgendaFilterFixture(cutoff)
	fixture.Issues = append(fixture.Issues, jira.Issue{Key: "DCAI-10", Type: "Task", ParentKey: "DCAI-2", Status: "In Progress"})
	app := newWritablePrioApp(t, agendaFilterJira{fixture})
	cmd := exec.CommandContext(t.Context(), "node", "e2e/prio-filter-results.mjs", app.URL)
	cmd.Dir = "../.."
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}
