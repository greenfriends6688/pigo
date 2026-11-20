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

type fakeSubagentSource struct{ items []SubagentSession }

func (f *fakeSubagentSource) SubagentSessions() []SubagentSession        { return f.items }
func (f *fakeSubagentSource) SubagentMessages(string) ([]Message, error) { return nil, nil }

func TestLocalPiMergeFromSource(t *testing.T) {
	now := time.Now()
	src := &fakeLocalPiSource{items: []LocalPiSession{
		{ID: LocalPiID("/tmp/alpha/a"), Path: "/tmp/alpha/a", Title: "甲会话", Cwd: "/tmp/alpha", ProjectKey: "projecta", ProjectTitle: "alpha", UpdatedAt: now},
		{ID: LocalPiID("/tmp/beta/b"), Path: "/tmp/beta/b", Title: "乙会话", Cwd: "/tmp/beta", ProjectKey: "projectb", ProjectTitle: "beta", UpdatedAt: now.Add(-time.Hour)},
		{ID: LocalPiID("/tmp/alpha/c"), Path: "/tmp/alpha/c", Title: "丙会话", Cwd: "/tmp/alpha", ProjectKey: "projecta", ProjectTitle: "alpha", UpdatedAt: now.Add(-2 * time.Hour)},
	}}
	// alpha 是已添加项目：它的会话要混排进该项目，而不是新开伪项目。
	projects := []Project{{ID: "real-alpha", Name: "alpha", Path: "/tmp/alpha"}}
	threads := []Thread{{ID: "pigo-1", Title: "已有会话", ProjectID: "real-alpha"}}
	sub := &fakeSubagentSource{items: []SubagentSession{
		{ID: LocalPiSubagentIDPrefix + "sub1", Title: "子代理", Source: "Pi 子代理",
			Path: "/tmp/alpha/sub", ParentSidebarID: LocalPiID("/tmp/alpha/a"), UpdatedAt: now},
	}}

	merge := localPiMergeFromSource(src, sub, projects, threads, "")

	// alpha 项目不进伪项目；beta 生成一个伪项目。
	if len(merge.extraProjects) != 1 || merge.extraProjects[0].Name != "beta" {
		t.Fatalf("extraProjects = %+v", merge.extraProjects)
	}
	if !IsLocalPiProjectID(merge.extraProjects[0].ID) {
		t.Errorf("pseudo project ID = %q", merge.extraProjects[0].ID)
	}

	alpha := merge.threadsByProj["real-alpha"]
	// 两条主会话 + 一条折叠在父行下的子代理。
	if len(alpha) != 3 {
		t.Fatalf("real-alpha threads = %+v", alpha)
	}
	// 子代理折叠在父会话下：IsHelper + ParentThreadID 指向父行。
	foundSub := false
	for _, th := range alpha {
		if th.ID == LocalPiSubagentIDPrefix+"sub1" {
			foundSub = true
			if !th.IsHelper || th.ParentThreadID != LocalPiID("/tmp/alpha/a") {
				t.Errorf("sub thread = %+v", th)
			}
		}
	}
	if !foundSub {
		t.Fatalf("subagent thread missing in real-alpha: %+v", alpha)
	}

	beta := merge.threadsByProj[merge.extraProjects[0].ID]
	if len(beta) != 1 || beta[0].ID != LocalPiID("/tmp/beta/b") {
		t.Fatalf("beta threads = %+v", beta)
	}
	if beta[0].ProjectID != merge.extraProjects[0].ID {
		t.Errorf("beta thread projectID = %q", beta[0].ProjectID)
	}

	// 搜索按会话标题收窄；子代理父行被过滤掉后，其子会话也一并消失。
	filtered := localPiMergeFromSource(src, sub, projects, threads, "乙")
	if len(filtered.extraProjects) != 1 || len(filtered.threadsByProj[filtered.extraProjects[0].ID]) != 1 {
		t.Fatalf("filtered merge = %+v", filtered)
	}
	if list := filtered.threadsByProj["real-alpha"]; len(list) != 0 {
		t.Errorf("filtered alpha should be empty, got %+v", list)
	}

	// 已被采用的父会话（pigo 线程 ID）也能折叠：projOfThread 反查项目。
	adoptedSub := &fakeSubagentSource{items: []SubagentSession{
		{ID: LocalPiSubagentIDPrefix + "sub2", Title: "子代理二", Source: "Pi 子代理",
			Path: "/tmp/alpha/sub2", ParentSidebarID: "pigo-1", UpdatedAt: now},
	}}
	merge2 := localPiMergeFromSource(src, adoptedSub, projects, threads, "")
	list := merge2.threadsByProj["real-alpha"]
	if len(list) != 3 {
		t.Fatalf("adopted-parent fold = %+v", list)
	}
	for _, th := range list {
		if th.ID == LocalPiSubagentIDPrefix+"sub2" && th.ParentThreadID != "pigo-1" {
			t.Errorf("sub2 parent = %q", th.ParentThreadID)
		}
	}
}
