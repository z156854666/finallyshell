package app

import (
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

// terminalArea shows the active session's terminal, its panes, or what
// keeps it from showing.
func (a *App) terminalArea(c *ui.Context) {
	s := a.current()
	if s == nil || s.isNewTab() {
		a.startPage(c, s)
		return
	}
	if s.isRDP() {
		a.rdpArea(c, s)
		return
	}
	colors := a.termColors()
	termText := colors.Foreground
	area := ui.Column(c.Key(s.ID)).Fill().Background(colors.Background)
	a.reconnectShortcut(area, s)
	area.Children(func() {
		if s.status != statusConnected {
			a.statusBanner(c, s)
		}
		if s.term() != nil {
			a.paneArea(c, s)
			if a.commandBarOn() {
				a.commandBar(c, s)
			}
			return
		}
		connecting := s.status == statusConnecting
		msg := ui.Column(c.Key(connecting)).Grow(1).Center().Gap(12)
		if !connecting {
			// For the key that connects again.
			msg.Focusable().FocusRing(false).AutoFocus()
		}
		msg.Children(func() {
			if s.status == statusConnecting {
				ui.Spinner(c).TextColor(termText).FontSize(22)
				ui.Text(c, locales.ConnectingTo(s.target())).TextColor(termText)
			} else {
				ui.Text(c, s.statusText()).TextColor(termText).FontSize(15)
			}
		})
		if a.commandBarOn() {
			a.commandBar(c, s) // disabled, until the shell is there
		}
	})
}

// statusBanner is the bar over the terminal of a session that is not
// connected, with what went wrong and a button to connect again. A session
// connecting again keeps the screen it showed under it, which says
// "Reconnecting" in orange above that rather than going blank.
func (a *App) statusBanner(c *ui.Context, s *Session) {
	connecting := s.status == statusConnecting
	if connecting && s.term() == nil {
		return
	}
	bg := ui.Hex("#7f1d1d")
	if connecting {
		bg = ui.Hex("#c2410c")
	}
	ui.Row(c).Background(bg).Padding(6, 10).Gap(10).Children(func() {
		msg := s.statusText()
		if connecting {
			msg = locales.Reconnecting()
		}
		if s.err != nil {
			msg = describeError(s.err)
		}
		ui.Text(c, msg).TextColor(ui.Hex("#fef2f2")).Grow(1).MinWidth(0)
		if s.status != statusConnecting && isAgentError(s.err) && ui.Button(c, locales.AgentSettings()).Clicked() {
			a.openAgentSettings()
		}
		if s.status != statusConnecting {
			// The key the server has now, and the record of the old one:
			// reconnecting says so rather than failing the same way.
			label := locales.Reconnect()
			if _, changed := hostKeyChanged(s.err); changed {
				label = locales.ReconnectForgetHostKey()
			}
			if ui.Button(c, label).Clicked() {
				a.reconnect(s)
			}
		}
	})
}
