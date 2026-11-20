package pigoui

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

// LocalPiIDPrefix 是本地 pi 会话在侧栏里的 ID 前缀。
// pigo 自己的会话 ID 是 UUID，加前缀后两侧 ID 永不冲突；前缀后面就是 jsonl 路径，
// 点开时据此读消息、采用会话，pi 仍然是 jsonl 的真源。
const LocalPiIDPrefix = "pi-local:"

// LocalPiID 把一个 jsonl 路径包装成不与 pigo 会话冲突的侧栏 ID。
func LocalPiID(path string) string { return LocalPiIDPrefix + path }

// IsLocalPiID 判断侧栏 ID 是否指向本地 pi 历史会话。
func IsLocalPiID(id string) bool { return strings.HasPrefix(id, LocalPiIDPrefix) }

// localPiProjectIDPrefix 是由本地 pi 会话 cwd 合成的伪项目 ID 前缀。
// cwd 匹配不到已添加项目时会话也要有归处：伪项目与真实项目同一套行样式渲染，
// 但不落库、不参与新建/批量等写操作。
const localPiProjectIDPrefix = LocalPiIDPrefix + "proj:"

// IsLocalPiProjectID 判断项目 ID 是否为本地 pi 会话合成的伪项目。
func IsLocalPiProjectID(id string) bool { return strings.HasPrefix(id, localPiProjectIDPrefix) }

// LocalPiSession 是侧栏展示一条本地 pi 会话所需的全部信息，全部为值类型。
// ProjectKey / ProjectTitle 来自 jsonl 头部的 cwd，用来并进默认项目树。
type LocalPiSession struct {
	ID, Path, Title, Preview, Cwd string
	ProjectKey, ProjectTitle      string
	UpdatedAt                     time.Time
}

// LocalPiSource 是把本地 pi 历史接进侧栏所需的最小接口。
// 实现方在后台扫描 jsonl 并只暴露缓存快照；UI 渲染不得直接读磁盘。
type LocalPiSource interface {
	// LocalPiSessions 返回只读快照的副本（只含主会话，子会话走 SubagentSessions）。
	LocalPiSessions() []LocalPiSession
	// LocalPiMessages 从 jsonl 读消息：现有 Client.History 只认 pigo 的 UUID，
	// 因此需要这个最小接口让本地会话点开后能看到历史。
	LocalPiMessages(path string) ([]Message, error)
	// OpenLocalPi 把已有的 pi 会话采用为 pigo 线程（sessionID 仍是 jsonl 路径），
	// 返回可直接选中的 pigo 线程 ID；以后由 pi 续写同一个 jsonl。
	OpenLocalPi(ctx context.Context, path string) (string, error)
}

// chatState.localPiSource 由 WithLocalPiSource 注入；nil 时侧栏不显示本地 pi 会话。

// localPiChangeNotifier 是来源可选实现的接口：快照更新后通知界面失效侧栏缓存。
type localPiChangeNotifier interface {
	AddOnChange(func())
}

// WithLocalPiSource 把本地 pi 会话来源注入到每个聊天窗口。
func WithLocalPiSource(src LocalPiSource) Option {
	return func(s *chatState) {
		s.localPiSource = src
		if notifier, ok := src.(localPiChangeNotifier); ok {
			notifier.AddOnChange(s.invalidate)
		}
	}
}

// localPiMerge 是一次合并的结果：伪项目与按项目 ID 追加的线程（含折叠的子代理）。
type localPiMerge struct {
	// extraProjects 是 cwd 匹配不到任何已添加项目时合成的伪项目，按最近会话时间倒序。
	extraProjects []Project
	// threadsByProj 按「最终项目 ID」给出要追加的线程；主会话与折叠在其下的子代理都在内。
	threadsByProj map[string][]Thread
}

// localPiMergeFromSource 把本地 pi 会话并进默认项目树：
//   - cwd 能匹配到已添加项目（路径等值）的会话直接挂到该项目下，与 pigo 会话混排；
//   - 匹配不到的按 cwd 合成伪项目（同样的文件夹行样式），排在真实项目之后参与排序；
//   - 子代理会话作为 IsHelper 线程挂到父会话行下，由既有的 bee 折叠渲染负责展示。
//
// projOfThread 用于把「已被采用的父会话」（pigo 线程 ID）映射回项目；找不到父会话的
// 子代理不折叠，仍可在右栏「子代理」面板里浏览。只做纯值拷贝，可在渲染帧里调用。
func localPiMergeFromSource(src LocalPiSource, sub subagentSource, projects []Project, threads []Thread, query string) localPiMerge {
	merge := localPiMerge{threadsByProj: make(map[string][]Thread)}
	if src == nil {
		return merge
	}
	lowerQuery := strings.ToLower(strings.TrimSpace(query))

	// 已添加项目按路径索引：本地会话 cwd 命中即并入该项目。
	projByPath := make(map[string]Project, len(projects))
	for _, p := range projects {
		if p.Path != "" {
			projByPath[localPiPathKey(p.Path)] = p
		}
	}
	// 父行 ID -> 项目 ID：本地父会话直接映射；已被采用的父会话（pigo 线程）从现有线程表反查。
	projByLocalRow := make(map[string]string)
	projByThreadID := make(map[string]string, len(threads))
	for _, th := range threads {
		if th.ProjectID != "" {
			projByThreadID[th.ID] = th.ProjectID
		}
	}

	groupOf := func(cwd string) (Project, bool) {
		if cwd == "" {
			return Project{}, false
		}
		if p, ok := projByPath[localPiPathKey(cwd)]; ok {
			return p, true
		}
		return Project{}, false
	}
	// projectFor 会话：命中已添加项目用之；否则生成/复用伪项目。
	pseudoByKey := make(map[string]Project)
	projectFor := func(in LocalPiSession) Project {
		if p, ok := groupOf(in.Cwd); ok {
			return p
		}
		key := in.ProjectKey
		if key == "" {
			key = localPiPathKey(in.Cwd)
		}
		if p, ok := pseudoByKey[key]; ok {
			return p
		}
		title := in.ProjectTitle
		if title == "" {
			title = "未归类项目"
		}
		p := Project{ID: localPiProjectIDPrefix + key, Name: title, Path: in.Cwd}
		pseudoByKey[key] = p
		return p
	}

	// 主会话：并进对应项目，同时登记父行映射供子代理折叠。
	items := src.LocalPiSessions()
	latestByProj := make(map[string]time.Time)
	for _, in := range items {
		if lowerQuery != "" &&
			!strings.Contains(strings.ToLower(in.Title), lowerQuery) &&
			!strings.Contains(strings.ToLower(in.ProjectTitle), lowerQuery) {
			continue
		}
		proj := projectFor(in)
		merge.threadsByProj[proj.ID] = append(merge.threadsByProj[proj.ID], Thread{
			ID:                in.ID,
			Title:             in.Title,
			ProjectID:         proj.ID,
			LastUserMessageAt: in.UpdatedAt,
			UpdatedAt:         in.UpdatedAt,
		})
		projByLocalRow[in.ID] = proj.ID
		if in.UpdatedAt.After(latestByProj[proj.ID]) {
			latestByProj[proj.ID] = in.UpdatedAt
		}
	}

	// 子代理会话：挂到父会话所在项目，IsHelper + ParentThreadID 走既有 bee 折叠渲染。
	if sub != nil {
		for _, sess := range sub.SubagentSessions() {
			if !IsLocalPiSubagentID(sess.ID) || sess.ParentSidebarID == "" {
				continue
			}
			projID := projByLocalRow[sess.ParentSidebarID]
			if projID == "" {
				projID = projByThreadID[sess.ParentSidebarID]
			}
			if projID == "" {
				continue
			}
			merge.threadsByProj[projID] = append(merge.threadsByProj[projID], Thread{
				ID:                sess.ID,
				Title:             sess.Title,
				ProjectID:         projID,
				IsHelper:          true,
				ParentThreadID:    sess.ParentSidebarID,
				LastUserMessageAt: sess.UpdatedAt,
				UpdatedAt:         sess.UpdatedAt,
			})
		}
	}

	// 伪项目：只保留仍有会话的，按最近会话时间倒序，排在真实项目之后。
	for _, p := range pseudoByKey {
		if list := merge.threadsByProj[p.ID]; len(list) > 0 {
			merge.extraProjects = append(merge.extraProjects, p)
		}
	}
	sort.Slice(merge.extraProjects, func(i, j int) bool {
		a, b := latestByProj[merge.extraProjects[i].ID], latestByProj[merge.extraProjects[j].ID]
		if a.Equal(b) {
			return merge.extraProjects[i].Name < merge.extraProjects[j].Name
		}
		return a.After(b)
	})
	return merge
}

// localPiPathKey 归一化路径用于匹配：clean + 统一小写（macOS 大小写不敏感）。
func localPiPathKey(p string) string {
	if p == "" {
		return ""
	}
	return strings.ToLower(filepath.Clean(p))
}

// openLocalPiThread 点开本地会话：后台把 jsonl 采用为 pigo 线程（sessionID 仍是 jsonl），
// 然后回到主线程选中它；消息此时由来源从 jsonl 读出并镜像进线程历史。
func (s *chatState) openLocalPiThread(id string) {
	if s.localPiSource == nil || !IsLocalPiID(id) || IsLocalPiSubagentID(id) {
		return
	}
	path := strings.TrimPrefix(id, LocalPiIDPrefix)
	s.setToast("正在打开本地 Pi 会话…")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		tid, err := s.localPiSource.OpenLocalPi(ctx, path)
		if err != nil {
			s.setToast("打开本地 Pi 会话失败: " + err.Error())
			return
		}
		mygo.RunOnMain(func() { s.selectThread(tid) })
	}()
}
