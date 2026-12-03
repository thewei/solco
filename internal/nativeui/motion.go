package nativeui

import (
	"time"

	"github.com/egoist/mygo/ui"
)

/**
 * [INPUT]: 无（纯常量）
 * [OUTPUT]: 提供动效时长四档 motionColor / motionRow / motionPanel / motionHandOver，外加刘海岛形状弹簧 motionIsland；按压反馈 pressFeedback（按下时控件微缩，走 AnimatePose 的纯变换通道，随系统“减少动态效果”立即到位）与两个进出场预设 listRowMotion（增删行：淡入、折叠、邻行让位）/paneEnterFrom（同位替换的窗格推入）
 * [POS]: nativeui 里所有 ui.ElementTransition / Animate 的时长唯一来源（2026-11-01 收口，此前散落 120/140/150/160/170/180/190ms 七种）；侧栏滑动 panelSlideDuration 与工作区进入 260ms 是整页级长动效，不在这四档里；刘海岛的形状从刘海长大/收回是一个弹簧（520ms），自成一档 motionIsland
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

// The four lengths a small piece of the interface may take to change. Callers
// name the one that fits and never write a duration of their own.
const (
	// motionColor eases a face between rest, hover and selection.
	motionColor = 120 * time.Millisecond
	// motionRow is a row or small item arriving, leaving or turning (a chevron).
	motionRow = 140 * time.Millisecond
	// motionPanel is a chip, card or panel growing, shrinking or sliding.
	motionPanel = 160 * time.Millisecond
	// motionHandOver is one shape giving way to the next (the status slot).
	motionHandOver = 180 * time.Millisecond
)

// motionIsland is the notch island's shape growing out of the housing and back:
// a spring, not a transition, so it is not one of the four above.
const motionIsland = 520 * time.Millisecond

// listRowMotion is for a row of a list that gains and loses rows while it is
// on screen (feedback threads, search results): a new row fades in, a removed
// one collapses to nothing, and the rows around them slide into the gap
// instead of jumping. Rows need a Key; the colors still ease on hover/select.
var listRowMotion = ui.ElementTransition{
	Colors: true, Position: true, Duration: motionRow,
	Enter: &ui.Motion{},
	Exit:  &ui.Motion{Collapse: true},
}

// paneEnterFrom is a pane that replaces another in the same parent (the list
// and the thread of a compact master/detail page): it slides dx DIPs while it
// fades in, so going forward and back read as one push, in motionPanel.
func paneEnterFrom(dx float32) ui.ElementTransition {
	return ui.ElementTransition{Duration: motionPanel, Enter: &ui.Motion{X: dx}}
}

// pressScale is how far a pressed control sinks. 3% reads as a physical press
// on a 28-36pt button and is invisible on a large card, which is why it is a
// scale and not a fixed inset.
const pressScale float32 = 0.97

// motionPress is the sink and the rebound: a short curve (a spring would
// overshoot on a 100ms touch and look like a wobble).
const motionPressLength = 100 * time.Millisecond

var motionPress = ui.Animation{Duration: motionPressLength, Ease: ui.EaseOut}

// pressFeedback sinks el while the pointer holds it down. It is the one owner
// of press motion: every button face (controls.go, gorexIconFace) calls it, so
// no page writes its own. AnimatePose runs on the transform/opacity channel
// (the cheapest path, no relayout) and settles at once under Reduce Motion.
func pressFeedback(el ui.Element) ui.Element {
	pose := ui.Pose{}
	if el.Pressed() {
		pose.Scale = pressScale
	}
	return el.AnimatePose(pose, motionPress)
}
