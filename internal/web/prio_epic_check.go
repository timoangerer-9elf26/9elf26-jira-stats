package web

import (
	"fmt"
	"strings"

	"github.com/timoangerer-9elf26/9elf26-jira-stats/internal/store"
)

type prioEpicSuggestion struct {
	TargetGroup string
	Label       string
	Reason      string
	ChildCount  int
	Children    []prioEpicChildGroup
	Transitions []prioTicketTransition
}

type prioEpicChildGroup struct {
	Label    string
	Canceled bool
	Issues   []prioEpicChild
}

type prioEpicChild struct {
	Key, Summary, Status, Href string
}

func (s *Server) prioEpicSuggestions(issues []store.PrioIssue) map[string]*prioEpicSuggestion {
	childrenByParent := make(map[string][]store.PrioIssue)
	for _, issue := range issues {
		if issue.ParentKey != "" {
			childrenByParent[issue.ParentKey] = append(childrenByParent[issue.ParentKey], issue)
		}
	}
	suggestions := make(map[string]*prioEpicSuggestion)
	for _, issue := range issues {
		if !strings.EqualFold(issue.Type, "Epic") {
			continue
		}
		status := prioStatusGroup(issue.Status)
		if status != statusPlanned && status != "doing" && status != "done" {
			continue
		}
		children := childrenByParent[issue.Key]
		byGroup := make(map[string][]prioEpicChild)
		for _, child := range children {
			group := prioStatusGroup(child.Status)
			if strings.EqualFold(child.Status, "Canceled") {
				group = "canceled"
			}
			byGroup[group] = append(byGroup[group], prioEpicChild{
				Key: child.Key, Summary: child.Summary, Status: child.Status, Href: s.prioRelatedIssueHref(child.Key),
			})
		}

		relevant := len(children) - len(byGroup["canceled"])
		if relevant == 0 {
			continue
		}
		planned, doing, done := len(byGroup[statusPlanned]), len(byGroup["doing"]), len(byGroup["done"])
		suggestion := &prioEpicSuggestion{ChildCount: len(children)}
		switch {
		case status == "done" && planned+doing > 0:
			suggestion.TargetGroup, suggestion.Label = "doing", "In Arbeit"
			suggestion.Reason = fmt.Sprintf("Epic fertig, aber %s offen", prioChildCount(planned+doing))
		case done == relevant:
			suggestion.TargetGroup, suggestion.Label = "done", "Fertig"
			suggestion.Reason = prioChildCount(done) + " fertig"
			if done > 1 {
				suggestion.Reason = "Alle " + suggestion.Reason
			}
		case doing > 0:
			suggestion.TargetGroup, suggestion.Label = "doing", "In Arbeit"
			suggestion.Reason = prioChildCount(doing) + " in Arbeit"
		case done > 0 && planned > 0:
			suggestion.TargetGroup, suggestion.Label = "doing", "In Arbeit"
			suggestion.Reason = fmt.Sprintf("%d von %d Kindern fertig", done, relevant)
		}
		if suggestion.TargetGroup == "" || suggestion.TargetGroup == status {
			continue
		}
		for _, group := range []struct{ id, label string }{
			{statusPlanned, "Offen"}, {"doing", "In Arbeit"}, {"done", "Fertig"},
			{"canceled", "Canceled"}, {"other", "Weitere Status"},
		} {
			if children := byGroup[group.id]; len(children) > 0 || group.id == statusPlanned || group.id == "doing" || group.id == "done" {
				suggestion.Children = append(suggestion.Children, prioEpicChildGroup{
					Label: group.label, Canceled: group.id == "canceled", Issues: children,
				})
			}
		}
		suggestions[issue.Key] = suggestion
	}
	return suggestions
}

func prioChildCount(n int) string {
	if n == 1 {
		return "1 Kind"
	}
	return fmt.Sprintf("%d Kinder", n)
}

func (panel *prioTicketPanel) showEpicSuggestion(suggestion *prioEpicSuggestion) {
	panel.EpicSuggestion = suggestion
	other := panel.Transitions[:0]
	for _, transition := range panel.Transitions {
		if prioStatusGroup(transition.Target) == suggestion.TargetGroup {
			suggestion.Transitions = append(suggestion.Transitions, transition)
		} else {
			other = append(other, transition)
		}
	}
	panel.Transitions = other
}
