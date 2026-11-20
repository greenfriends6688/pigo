package pigoui

// 本文件提供「在终端里执行一段命令」的通用能力：把命令写成临时脚本再交给系统终端打开。
// 供应商的安装/登录/更新引导已随多智能体支持一起移除，这里只保留 Git 安装等通用入口。

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo"

	"pigo/internal/procattr"
)

var providerTerminalGOOS = runtime.GOOS

// providerInstallScript 生成终端脚本内容：macOS/Linux 用登录 zsh，
// Windows 下 npm 命令前补 Node.js 的检查与安装。
func providerInstallScript(goos, cmd string) string {
	if goos != "windows" {
		return "#!/bin/zsh -l\n" + cmd + "\n"
	}
	if strings.HasPrefix(strings.TrimSpace(cmd), "npm ") || strings.TrimSpace(cmd) == "npm" {
		return `if (-not (Get-Command npm -ErrorAction SilentlyContinue)) {
    winget install -e --id OpenJS.NodeJS.LTS --accept-source-agreements --accept-package-agreements
    $env:Path = [Environment]::GetEnvironmentVariable('Path', 'Machine') + ';' + [Environment]::GetEnvironmentVariable('Path', 'User') + ';' + $env:Path
    if (-not (Get-Command npm -ErrorAction SilentlyContinue)) {
        Write-Host '需要先安装 Node.js：https://nodejs.org'
        exit 1
    }
}
` + cmd + "\n"
	}
	return cmd + "\n"
}

// openTerminalScript 把命令写成临时脚本并在系统终端里打开执行。
func openTerminalScript(name, cmd string) error {
	dir := filepath.Join(os.TempDir(), "mcode-login")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	ext := ".command"
	if runtime.GOOS == "windows" {
		ext = ".ps1"
	}
	scriptPath := filepath.Join(dir, name+ext)
	content := providerInstallScript(runtime.GOOS, cmd)
	if runtime.GOOS == "windows" {
		content = "\ufeff" + content
	}
	if err := os.WriteFile(scriptPath, []byte(content), 0o755); err != nil {
		return err
	}
	switch runtime.GOOS {
	case "windows":
		return procattr.HideWindow(exec.Command("cmd", "/c", "start", "", "powershell.exe", "-NoExit", "-ExecutionPolicy", "Bypass", "-File", scriptPath)).Run()
	case "darwin":
		return exec.Command("open", scriptPath).Run()
	default:
		return mygo.Shell.OpenPath(scriptPath)
	}
}
