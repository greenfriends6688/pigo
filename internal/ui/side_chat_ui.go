package pigoui

import (
	"context"
	"time"
)

// openSideChat 从指定会话分叉侧聊并选中新线程；交互节奏与 forwardThread 一致：
// toast 反馈、后台执行、成功后刷新项目会话列表并选中。
func (s *chatState) openSideChat(projectID, threadID string) {
	if s == nil || s.client == nil {
		return
	}
	s.mu.Lock()
	if s.sideChatInflight == nil {
		s.sideChatInflight = make(map[string]bool)
	}
	if s.sideChatInflight[threadID] {
		s.mu.Unlock()
		s.setToast("正在创建侧聊…")
		return
	}
	s.sideChatInflight[threadID] = true
	s.mu.Unlock()
	go func() {
		defer func() {
			s.mu.Lock()
			delete(s.sideChatInflight, threadID)
			s.mu.Unlock()
		}()
		s.setToast("正在创建侧聊…")
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		newThreadID, err := s.client.OpenSideChat(ctx, threadID)
		if err != nil {
			s.setToast("创建侧聊失败: " + err.Error())
			return
		}
		if projectID != "" {
			threads, err := s.client.Threads(ctx, projectID)
			if err == nil {
				s.mu.Lock()
				s.threadsByProj[projectID] = s.reconcileProjectThreadsLocked(projectID, threads)
				var all []Thread
				for _, list := range s.threadsByProj {
					all = append(all, list...)
				}
				s.threads = SortThreads(all)
				s.bumpThreadsRuntimeLocked()
				s.mu.Unlock()
			}
		}
		s.closeWorkspace()
		s.selectThread(newThreadID)
	}()
}
