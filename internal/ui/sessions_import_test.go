package pigoui

import (
	"context"
	"testing"
	"time"
)

type fakeLocalPiSource struct{ items []LocalPiSession }

func (f *fakeLocalPiSource) LocalPiSessions() []LocalPiSession                   { return f.items }
func (f *fakeLocalPiSource) LocalPiMessages(string) ([]Message, error)           { return nil, nil }
func (f *fakeLocalPiSource) OpenLocalPi(context.Context, string) (string, error) { return "", nil }

func TestLocalPiGroupsFromSource(t *testing.T) {
	now := time.Now()
	src := &fakeLocalPiSource{items: []LocalPiSession{
		{ID: "a", Title: "甲会话", ProjectKey: "proj-a", ProjectTitle: "alpha", UpdatedAt: now},
		{ID: "b", Title: "乙会话", ProjectKey: "proj-b", ProjectTitle: "beta", UpdatedAt: now.Add(-time.Hour)},
		{ID: "c", Title: "丙会话", ProjectKey: "proj-a", ProjectTitle: "alpha", UpdatedAt: now.Add(-2 * time.Hour)},
	}}

	groups := localPiGroupsFromSource(src, "")
	if len(groups) != 2 {
		t.Fatalf("want 2 groups, got %d", len(groups))
	}
	if groups[0].Title != "alpha" || groups[1].Title != "beta" {
		t.Fatalf("group order = %q, %q", groups[0].Title, groups[1].Title)
	}
	if len(groups[0].Items) != 2 || groups[0].Items[0].ID != "a" || groups[0].Items[1].ID != "c" {
		t.Errorf("alpha items = %+v", groups[0].Items)
	}
	// 行仍使用独立 namespace，右键菜单不该作用到真实项目。
	for _, g := range groups {
		for _, item := range g.Items {
			if item.ProjectID != LocalPiIDPrefix {
				t.Errorf("item %s projectID = %q", item.ID, item.ProjectID)
			}
		}
	}

	filtered := localPiGroupsFromSource(src, "beta")
	if len(filtered) != 1 || filtered[0].Title != "beta" || len(filtered[0].Items) != 1 {
		t.Fatalf("filter by project title failed: %+v", filtered)
	}
	filtered = localPiGroupsFromSource(src, "丙")
	if len(filtered) != 1 || filtered[0].Items[0].ID != "c" {
		t.Fatalf("filter by session title failed: %+v", filtered)
	}
}
