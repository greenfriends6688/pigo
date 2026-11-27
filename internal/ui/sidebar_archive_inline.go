package pigoui

import (
	"context"

	"github.com/egoist/mygo/ui"
)

// loadArchivedForSidebar 在后台拉取全部已归档会话；切到归档视图时调用。
// 与 pigo-mygo 一致：归档不是弹窗，而是把侧栏的每个项目会话列表换成该项目
// 已归档的会话，右键菜单里可「取消归档」。
func (s *chatState) loadArchivedForSidebar() {
	if s == nil || s.client == nil {
		return
	}
	go func() {
		ctx := context.Background()
		threads, err := s.client.ArchivedThreads(ctx)
		if err != nil {
			s.setToast("获取归档会话失败: " + err.Error())
			return
		}
		projects, err := s.client.Projects(ctx)
		pMap := make(map[string]string)
		if err == nil {
			for _, p := range projects {
				pMap[p.ID] = p.Name
			}
		}
		s.mu.Lock()
		s.archivedThreads = threads
		s.archivedProjects = pMap
		s.archiveViewLoaded = true
		s.mu.Unlock()
		s.invalidate()
	}()
}

// toggleArchiveView 切换侧栏普通视图 / 归档视图（pigo-mygo 式内联切换）。
func (s *chatState) toggleArchiveView() {
	s.mu.Lock()
	s.sidebarArchiveView = !s.sidebarArchiveView
	needLoad := s.sidebarArchiveView && !s.archiveViewLoaded
	s.mu.Unlock()
	if needLoad {
		s.loadArchivedForSidebar()
	}
	s.invalidate()
}

// archivedForProject 返回某项目在归档视图下应显示的会话；非归档视图返回 nil。
func (s *chatState) archivedForProject(projectID string) []Thread {
	if !s.sidebarArchiveView {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Thread
	for _, th := range s.archivedThreads {
		if th.ProjectID == projectID {
			out = append(out, th)
		}
	}
	return SortThreads(out)
}

// unarchiveFromSidebar 从归档视图把会话恢复，并刷新归档列表。
func (s *chatState) unarchiveFromSidebar(id string) {
	if s == nil || id == "" {
		return
	}
	go func() {
		if err := s.client.SetThreadArchived(id, false); err != nil {
			s.setToast("取消归档失败: " + err.Error())
			return
		}
		s.mu.Lock()
		var rest []Thread
		for _, th := range s.archivedThreads {
			if th.ID != id {
				rest = append(rest, th)
			}
		}
		s.archivedThreads = rest
		s.mu.Unlock()
		s.reloadProjectThreads("")
		s.invalidate()
		s.setToast("已恢复会话")
	}()
}

// renderArchiveToggle 渲染项目右键菜单里的「查看已归档 / 查看全部会话」项，
// 与 pigo-mygo 的 projectMenuItems 一致。
func renderArchiveMenuItems(c *ui.Context, s *chatState, m *ui.Menu, projectID string, archivedCount int) {
	label := "查看已归档"
	if s.sidebarArchiveView {
		label = "查看全部会话"
	}
	if m.Item(label + " · " + itoaSimple(archivedCount)).Chosen() {
		s.toggleArchiveView()
	}
}

func itoaSimple(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
