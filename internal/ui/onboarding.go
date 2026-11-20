package pigoui

// 本文件是新用户引导：产品只支持 pi 一个智能体，引导只有「欢迎 → 安装 Pi → 准备好了」三步。

import (
	"fmt"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"pigo/internal/i18n"
)

// onboardingStep 保存新手引导的当前步骤。
type onboardingStep int

const (
	onboardingWelcome onboardingStep = iota
	onboardingAgents
	onboardingFinish
)

// onboardingUI 保存新手引导所需的状态。
type onboardingUI struct {
	mu                     sync.Mutex
	open                   bool
	step                   onboardingStep
	suspendedForSettings   bool
	nodeOK, npmOK, probing bool
	lastRefresh            time.Time
	saveError              string
	generation             uint64
	animatedStep           onboardingStep
	direction              float32
	animateOpen            bool
}

var onboardingStates = struct {
	sync.Mutex
	states map[*chatState]*onboardingUI
}{states: make(map[*chatState]*onboardingUI)}

var onboardingComplete = CompleteOnboarding

// onboardingState 返回（必要时创建）某个会话的引导状态。
func onboardingState(s *chatState) *onboardingUI {
	onboardingStates.Lock()
	defer onboardingStates.Unlock()
	if onboardingStates.states[s] == nil {
		onboardingStates.states[s] = &onboardingUI{}
	}
	return onboardingStates.states[s]
}

// onboardingNextStep 返回下一步。
func onboardingNextStep(step onboardingStep) onboardingStep {
	if step >= onboardingFinish {
		return onboardingFinish
	}
	return step + 1
}

// onboardingPrevStep 返回上一步。
func onboardingPrevStep(step onboardingStep) onboardingStep {
	if step <= onboardingWelcome {
		return onboardingWelcome
	}
	return step - 1
}

// openOnboarding 打开引导。
func openOnboarding(s *chatState) {
	if s == nil {
		return
	}
	u := onboardingState(s)
	u.mu.Lock()
	u.open, u.step = true, onboardingWelcome
	u.suspendedForSettings, u.saveError, u.animateOpen = false, "", true
	u.animatedStep, u.direction = onboardingWelcome, 1
	u.mu.Unlock()
	refreshOnboarding(s)
}

// closeOnboarding 关闭引导；complete 表示这是正常完成，需要落盘。
func closeOnboarding(s *chatState, complete bool) {
	if s == nil {
		return
	}
	u := onboardingState(s)
	if complete {
		if err := onboardingComplete(); err != nil {
			u.mu.Lock()
			u.saveError = i18n.T("onboarding.saveError")
			u.mu.Unlock()
			s.invalidate()
			return
		}
	}
	u.mu.Lock()
	u.open = false
	u.suspendedForSettings = false
	u.mu.Unlock()
	onboardingStates.Lock()
	delete(onboardingStates.states, s)
	onboardingStates.Unlock()
	s.invalidate()
}

// refreshOnboarding 重新检测 pi 的安装状态与 Node.js 前置条件。
func refreshOnboarding(s *chatState) {
	if st := getChatSettings(s); st != nil {
		st.recheckProvider()
	}
	u := onboardingState(s)
	u.mu.Lock()
	u.generation++
	generation := u.generation
	u.probing = true
	u.lastRefresh = time.Now()
	u.mu.Unlock()
	go func() {
		node, npm := probeOnboardingPrerequisites()
		u.mu.Lock()
		if u.generation == generation {
			u.nodeOK, u.npmOK, u.probing = node, npm, false
		}
		u.mu.Unlock()
		s.invalidate()
	}()
	s.invalidate()
}

// onboardingSuspend 在打开设置页时暂时隐藏引导。
func onboardingSuspend(s *chatState, page string, gateway bool) {
	st := getChatSettings(s)
	if st == nil {
		return
	}
	u := onboardingState(s)
	u.mu.Lock()
	u.suspendedForSettings = true
	u.mu.Unlock()
	openSettingsWindow(s, page)
}

// onboardingResume 在设置页关闭后恢复引导；返回当前是否应显示引导。
func onboardingResume(s *chatState, st *SettingsState) bool {
	onboardingStates.Lock()
	u := onboardingStates.states[s]
	onboardingStates.Unlock()
	if u == nil {
		return false
	}
	settingsOpen := st != nil && st.IsOpen()
	u.mu.Lock()
	resume := u.open && u.suspendedForSettings && !settingsOpen
	if resume {
		u.suspendedForSettings = false
	}
	visible := u.open && !u.suspendedForSettings
	u.mu.Unlock()
	if resume {
		refreshOnboarding(s)
	}
	return visible && !settingsOpen
}

// onboardingSetStep 切换步骤。
func onboardingSetStep(s *chatState, step onboardingStep) {
	u := onboardingState(s)
	u.mu.Lock()
	u.step = step
	u.mu.Unlock()
	s.invalidate()
}

// onboardingInstallDisabled 判断安装入口是否被前置条件挡住。
func onboardingInstallDisabled(node, npm, probing bool) bool {
	return onboardingNeedsNode("pi") && (probing || !node || !npm)
}

// localizedStatus 把上游状态文案换成当前语种；上游来自非本次改造范围的代码，
// 这里只做展示层映射，未知状态原样返回，避免编造业务术语。
func localizedStatus(status string) string {
	switch status {
	case "检查中":
		return i18n.T("onboarding.checking")
	case "检测失败":
		return i18n.T("onboarding.detectionFailed")
	case "未安装":
		return i18n.T("onboarding.notInstalled")
	case "已就绪":
		return i18n.T("onboarding.ready")
	case "已安装":
		return i18n.T("onboarding.installed")
	case "安装中":
		return i18n.T("onboarding.installing")
	case "内置运行时":
		return i18n.T("onboarding.bundledRuntime")
	}
	return status
}

// onboardingProviderStatus 返回 pi 的引导状态摘要。
func onboardingProviderStatus(st *SettingsState, id string) providerListEntry {
	if st == nil {
		return providerListEntry{Status: "检查中"}
	}
	st.mu.Lock()
	loaded := st.providerRows.loaded
	loading := st.providerRows.loading
	loadErr := st.providerRows.loadErr
	st.mu.Unlock()
	if loading || !loaded {
		return providerListEntry{Status: "检查中"}
	}
	if loadErr != "" {
		return providerListEntry{Status: "检测失败"}
	}
	return providerStatusFor(st, id)
}

// onboardingStatusTone 按状态取徽标色调。
func onboardingStatusTone(status providerListEntry, missing bool) Tone {
	if status.ready {
		return ToneSuccess
	}
	if status.Status == "检测失败" {
		return ToneDanger
	}
	if missing {
		return ToneWarning
	}
	return ToneNeutral
}

// onboardingProviderRow 渲染单项智能体状态卡。
func onboardingProviderRow(c *ui.Context, s *chatState, st *SettingsState, id string, index int) {
	status := onboardingProviderStatus(st, id)
	missing := status.Status != "检查中" && status.Status != "检测失败" && status.Status == "未安装"
	u := onboardingState(s)
	u.mu.Lock()
	node, npm, probing := u.nodeOK, u.npmOK, u.probing
	u.mu.Unlock()
	msg := ""
	if st != nil {
		st.mu.Lock()
		msg = st.providerRows.updateMsg[id]
		st.mu.Unlock()
	}
	row := ui.Column(c.Key("onboarding-provider-" + id)).FillWidth().Gap(Space1).Padding(Space3).Radius(RadiusMD).Background(ThemeSurfaceCard(c))
	onboardingEntry(c, row, index)
	row.Children(func() {
		ui.Row(c).FillWidth().Gap(Space3).AlignItems(ui.Center).Children(func() {
			renderProviderRowIcon(c, id, IconMD)
			ui.Text(c, providerDisplayName(id)).FontSize(uiFont(TypeBody)).Grow(1)
			onboardingBadge(c, "onboarding-status-"+id, localizedStatus(status.Status), onboardingStatusTone(status, missing))
			Button(c, ButtonOpts{Key: "onboarding-action-" + id, Text: i18n.T("onboarding.settings"), Variant: ButtonSecondary, Size: ControlSM, Disabled: st == nil, OnClick: func() {
				onboardingSuspend(s, "models", false)
			}})
		})
		if msg != "" {
			ui.Text(c, msg).FontSize(uiFont(TypeFootnote)).TextColor(ThemeDanger(c))
		}
		if missing && onboardingNeedsNode(id) && !probing && (!node || !npm) {
			ui.Text(c, i18n.T("onboarding.nodeRequired")).FontSize(uiFont(TypeCaption)).TextColor(ThemeWarning(c))
		}
	})
}

// onboardingButton 渲染引导底部按钮。
func onboardingButton(c *ui.Context, key, text string, primary bool, fn func()) {
	variant := ButtonSecondary
	if primary {
		variant = ButtonPrimary
	}
	Button(c, ButtonOpts{Key: key, Text: text, Variant: variant, OnClick: fn})
}

// renderOnboardingDialog 渲染引导弹窗。
func renderOnboardingDialog(c *ui.Context, s *chatState) {
	if s == nil {
		return
	}
	st := getChatSettings(s)
	if !onboardingResume(s, st) {
		return
	}
	u := onboardingState(s)
	u.mu.Lock()
	step, saveError, probing := u.step, u.saveError, u.probing
	u.mu.Unlock()
	open := true
	width, height := c.Size()
	width = min(float32(640), max(float32(0), width-32))
	height = max(float32(0), height-32)
	ui.DialogBase(c, &open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.Color{}.Alpha(ScrimOpacity))
		panel.MaxWidth(width).MaxHeight(height)
		card := applyElevation(c, ui.Column(c.Key("onboarding-card")).Label(i18n.T("onboarding.cardLabel")).Width(width).MaxHeight(height).Radius(RadiusLG).Background(ThemeWindowBg(c)).Border(Hairline, ThemeBorder(c)).Clip(), ElevDialog)
		u.mu.Lock()
		animateOpen := u.animateOpen
		u.animateOpen = false
		u.mu.Unlock()
		if animateOpen && !reduceMotion(c) {
			card.Jump("onboarding-open", 0)
		}
		pop := float32(1)
		if reduceMotion(c) {
			card.Jump("onboarding-open", 1)
		} else {
			pop = card.AnimateTo("onboarding-open", 1, springSnappy)
		}
		card.Scale(0.96+0.04*pop, 0.96+0.04*pop).Opacity(pop)
		panel.Children(func() {
			card.Children(func() {
				ui.Row(c.Key("onboarding-header")).FillWidth().Padding(Space4, Space5, 0, Space5).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Grow(1).Gap(Space2).AlignItems(ui.Center).Children(func() {
						for i := onboardingWelcome; i <= onboardingFinish; i++ {
							dot := ui.Box(c.Key(fmt.Sprintf("onboarding-dot-%d", i))).Height(Space2).Radius(RadiusPill)
							target := float32(0)
							if i == step {
								target = 1
							}
							v := dot.AnimateTo("active", target, ui.Animation{Duration: animateDuration(c, DurBase), Ease: motionEaseStandard})
							dot.Width(Space2 + Space3*v).Background(ThemeBorder(c).Mix(ThemeAccent(c), v))
						}
					})
					IconButton(c, IconButtonProps{Key: "onboarding-close", Icon: IconX(), Label: i18n.T("onboarding.close"), Variant: ButtonGhost, OnClick: func() { closeOnboarding(s, true) }})
				})
				ui.Scroll(c.Key("onboarding-scroll")).Grow(1).Padding(Space4, Space5).Children(func() {
					body := ui.Column(c.Key("onboarding-body")).FillWidth().Gap(Space4)
					u.mu.Lock()
					if u.animatedStep != step {
						if step < u.animatedStep {
							u.direction = -1
						} else {
							u.direction = 1
						}
						u.animatedStep = step
						if !reduceMotion(c) {
							body.Jump("step", 0)
						}
					}
					dir := u.direction
					u.mu.Unlock()
					progress := float32(1)
					if reduceMotion(c) {
						body.Jump("step", 1)
					} else {
						progress = body.AnimateTo("step", 1, springGentle)
					}
					body.Translate(dir*(1-progress)*24, 0).Opacity(progress).Children(func() { renderOnboardingStep(c, s, st, step) })
				})
				if saveError != "" {
					ui.Text(c, saveError).Padding(0, Space5, Space2, Space5).FontSize(uiFont(TypeFootnote)).TextColor(ThemeDanger(c))
				}
				ui.Row(c.Key("onboarding-footer")).FillWidth().Gap(Space2).Padding(Space3, Space5, Space5, Space5).AlignItems(ui.Center).Children(func() {
					if step > onboardingWelcome {
						onboardingButton(c, "onboarding-back", i18n.T("onboarding.back"), false, func() { onboardingSetStep(s, onboardingPrevStep(step)) })
					}
					ui.Box(c).Grow(1)
					switch step {
					case onboardingWelcome:
						onboardingButton(c, "onboarding-start-setup", i18n.T("onboarding.start"), true, func() { onboardingSetStep(s, onboardingAgents) })
					case onboardingFinish:
						onboardingButton(c, "onboarding-settings", i18n.T("onboarding.openSettings"), false, func() { onboardingSuspend(s, "models", false) })
						onboardingButton(c, "onboarding-start", i18n.T("onboarding.startUsing"), true, func() { closeOnboarding(s, true) })
					default:
						label := i18n.T("onboarding.redetect")
						if probing {
							label = i18n.T("onboarding.detecting")
						}
						Button(c, ButtonOpts{Key: "onboarding-refresh", Text: label, Variant: ButtonSecondary, Disabled: probing, OnClick: func() {
							refreshOnboarding(s)
							if step == onboardingAgents {
								prerequisitesRefresh(s)
							}
						}})
						onboardingButton(c, "onboarding-next", i18n.T("onboarding.next"), true, func() { onboardingSetStep(s, onboardingNextStep(step)) })
					}
				})
			})
		})
	})
	if !open {
		closeOnboarding(s, true)
	}
}

// renderOnboardingStep 渲染当前步骤内容。
func renderOnboardingStep(c *ui.Context, s *chatState, st *SettingsState, step onboardingStep) {
	titles := [...]string{i18n.T("onboarding.titleWelcome"), i18n.T("onboarding.titleAgents"), i18n.T("onboarding.titleFinish")}
	ui.Text(c, titles[step]).FontSize(uiFont(TypePageTitle)).TextColor(ThemePrimaryText(c))
	switch step {
	case onboardingWelcome:
		renderOnboardingHero(c)
		ui.Text(c, i18n.T("onboarding.welcomeDesc")).
			FontSize(uiFont(TypeBody)).
			TextColor(ThemeSecondaryText(c))
	case onboardingAgents:
		renderOnboardingPrerequisites(c, s)
	case onboardingFinish:
		status := onboardingProviderStatus(st, "pi")
		if status.ready {
			ui.Box(c.Key("onboarding-celebration-wrap")).Width(onboardingCelebrationSize).Height(onboardingCelebrationSize).Children(func() {
				if !reduceMotion(c) {
					ring := ui.Box(c.Key("onboarding-celebration-ring")).Absolute().Width(onboardingNodeSize).Height(onboardingNodeSize).Radius(RadiusPill).Border(Hairline, ThemeAccent(c))
					k := ring.Keyframes("ring", []ui.Keyframe{{Value: 0}, {At: animateDuration(c, DurSlow), Value: 1, Ease: ui.EaseOut}})
					ring.Scale(1+0.8*k, 1+0.8*k).Opacity(1 - k)
				}
				check := ui.Row(c.Key("onboarding-celebration")).Width(onboardingNodeSize).Height(onboardingNodeSize).Radius(RadiusPill).Background(ThemeAccent(c).Alpha(0.12)).AlignItems(ui.Center).Justify(ui.Center)
				pop := float32(1)
				if reduceMotion(c) {
					check.Jump("celebration", 1)
				} else {
					pop = check.AnimateTo("celebration", 1, springSnappy)
				}
				check.Scale(pop, pop).Opacity(pop).Children(func() { ui.Icon(c, IconCheck()).Size(IconLG, IconLG).TextColor(ThemeAccent(c)) })
			})
		}
		onboardingSummaryRow(c, 0, providerDisplayName("pi"), localizedStatus(status.Status), status.ready)
	}
}

// onboardingSummaryRow 渲染完成页中的单条状态。
func onboardingSummaryRow(c *ui.Context, index int, name, status string, ready bool) {
	row := ui.Row(c.Key("onboarding-summary-" + name)).Gap(Space2).AlignItems(ui.Center)
	onboardingEntry(c, row, index)
	row.Children(func() {
		if ready {
			ui.Icon(c, IconCheck()).Size(IconMD, IconMD).TextColor(ThemeAccent(c))
		} else {
			ui.Box(c).Width(Space2).Height(Space2).Radius(RadiusPill).Background(ThemeWarning(c))
		}
		ui.Text(c, i18n.Tf("onboarding.summary", name, status)).FontSize(uiFont(TypeBody))
	})
}
