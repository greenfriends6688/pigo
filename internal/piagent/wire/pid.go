package wire

// PID 返回 stdio 子进程的进程号；不是由 NewStdioTransport 创建的 transport 返回 0。
// 适配器用它按会话登记进程树（harness.ProcessRooter）。
func PID(t Transport) int {
	if p, ok := t.(interface{ PID() int }); ok {
		return p.PID()
	}
	return 0
}

// PID 返回子进程 PID。
func (t *stdioTransport) PID() int { return t.pid }
