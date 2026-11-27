package app

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/icons"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

// The connection manager is FinalShell's 连接管理器: a window of its own
// with the saved hosts in a tree of folders, searched as the user types.
// Connecting from it opens a session in the main window, as the start
// page does; deleting moves a host to the deleted ones, which "Show
// deleted" lists to restore or to delete for good. Rows are chosen one by
// one, or several at once with Cmd-click (Ctrl-click) and Shift-click,
// which the menus, Delete and dragging act on.

// WindowManager is the connection manager's window.
const WindowManager WindowKind = "manager"

// managerSpec is how the manager opens: a child of the main window that
// does not block it, and is large enough for the connection editor to be
// a sheet of it on macOS.
var managerSpec = WindowSpec{
	Kind:  WindowManager,
	Title: locales.ManagerTitle,
	Width: 900, Height: 640,
	MinWidth: 680, MinHeight: 420,
}

// managerItem is a row of the manager's tree: a folder, by its ID, or a
// host, by its.
type managerItem struct{ folder, host string }

func (it managerItem) isHost() bool { return it.host != "" }

// managerDrag is what dragging rows of the manager drags.
type managerDrag []managerItem

// managerState is what a tree of the saved hosts keeps while the app
// runs: the manager's, or the main window's Connections page
// (conntree.go), which has neither the filter, the deleted hosts nor a
// sort of its own, its hosts listed by name (nameOrder).
type managerState struct {
	// win is the window the tree is in: WindowManager, or WindowMain for
	// the Connections page. The editor it opens is a child of it.
	win WindowKind

	// The rows: the tree, the row last chosen, -1 for none, where the keys
	// move from, and the rows chosen — that one, or several, as Cmd-click
	// (Ctrl-click) and Shift-click choose them. The menus, Delete and
	// dragging act on them all.
	tree        ui.OutlineState[managerItem]
	row         int
	sel         ui.Selection[managerItem]
	sort        ui.SortOrder
	query       string
	filter      string // the folder shown, "" for all
	showDeleted bool
	// nameOrder lists the hosts by name where sort names no column: the
	// Connections page, which has no headers to sort by, keeps them
	// alphabetical, so that a connection renamed moves to its place.
	nameOrder bool

	opened bool // once opened, with every folder open
	focus  bool // the tree takes the focus in the next frame
	// pick is the item to choose in the next frame, showing it.
	pick *managerItem
	// beforeSearch are the folders open before the search opened those
	// holding what it found, to open again as it is cleared.
	beforeSearch []managerItem
	searching    bool

	prompt   *managerPrompt
	question *managerQuestion
	saveErr  func() string
	// notice says how the last import went, until the manager closes.
	notice func() string
	over   managerItem // the row a drag was over in the last frame
}

// managerPrompt asks for a name, of a new folder or for a rename.
type managerPrompt struct {
	title    func() string
	name     string
	optional bool // an empty name will do, as a host's
	ok       func(name string)
}

// managerQuestion asks before deleting.
type managerQuestion struct {
	title, body, ok func() string
	yes             func()
}

// reveal chooses it in the manager the next time it draws, alone, opening
// the folders it is in.
func (m *managerState) reveal(it managerItem) { m.pick = &it }

// openManager opens the connection manager, or brings it to the front,
// and the connection editor for a new host when there is no host to list.
func (a *App) openManager() { a.showManager(true) }

// showManager opens the connection manager, or brings it to the front.
// With newHost, a manager with no host to list opens the editor for a new
// host too; without, it opens alone, as the empty start page wants it, so
// that its Import is not behind the editor.
func (a *App) showManager(newHost bool) {
	m := &a.manager
	if a.windowOpen(WindowManager) {
		a.plat.FocusWindow(WindowManager)
		return
	}
	if !m.opened {
		m.opened = true
		for _, f := range a.hosts.Folders {
			m.tree.Open.Add(managerItem{folder: f.ID})
		}
	}
	m.focus, m.prompt, m.question, m.notice = true, nil, nil, nil
	if m.query != "" { // it opens without the last search
		m.query = ""
		a.searchChanged(m)
	}
	a.openWindow(managerSpec, a.managerView)
	if newHost && len(a.hosts.Live()) == 0 {
		a.chooseConnection(WindowManager, "", nil)
	}
}

// folderOf is the folder h shows in: "" when its folder is missing.
func (a *App) folderOf(h *config.Host) string {
	if a.hosts.Folder(h.Folder) == nil {
		return ""
	}
	return h.Folder
}

// managerTree is what the tree shows, as the search, the filter and the
// sort have it: the items at its top and those in each folder.
type managerTree struct {
	a       *App
	m       *managerState
	hosts   map[string][]*config.Host // shown, by folder
	matches map[string]bool           // the folders holding a host found
	search  bool
}

// newManagerTree is what the tree of m shows.
func (a *App) newManagerTree(m *managerState) *managerTree {
	words := strings.Fields(strings.ToLower(m.query))
	t := &managerTree{a: a, m: m, hosts: map[string][]*config.Host{}, matches: map[string]bool{}, search: len(words) > 0}
	for _, h := range a.hosts.Hosts {
		if h.Deleted() && !m.showDeleted || t.search && !hostMatches(h, words) {
			continue
		}
		folder := a.folderOf(h)
		t.hosts[folder] = append(t.hosts[folder], h)
		if t.search {
			for _, f := range a.hosts.FolderPath(folder) {
				t.matches[f.ID] = true
			}
		}
	}
	for folder, hosts := range t.hosts {
		t.hosts[folder] = sortHosts(hosts, m.hostOrder())
	}
	return t
}

// hostOrder is what the tree lists its hosts by: m.sort, or the name in
// the Connections page, which has no headers and so no sort of its own.
func (m *managerState) hostOrder() ui.SortOrder {
	if m.sort.Column == "" && m.nameOrder {
		return ui.SortOrder{Column: "name"}
	}
	return m.sort
}

// roots are the items at the top: of the folder the filter shows, or of
// the top level.
func (t *managerTree) roots() []managerItem { return t.contents(t.m.filter) }

// children are the items in a folder; nil for a host.
func (t *managerTree) children(it managerItem) []managerItem {
	if it.isHost() {
		return nil
	}
	return t.contents(it.folder)
}

// contents are the folders in the folder, then its hosts. A folder is
// never nil, so that it shows as one when empty.
func (t *managerTree) contents(folder string) []managerItem {
	out := []managerItem{}
	folders := t.a.hosts.Subfolders(folder)
	if t.m.sort.Column == "name" {
		folders = slices.Clone(folders)
		slices.SortStableFunc(folders, func(x, y *config.Folder) int {
			return sortDir(strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)), t.m.sort)
		})
	}
	for _, f := range folders {
		if !t.search || t.matches[f.ID] {
			out = append(out, managerItem{folder: f.ID})
		}
	}
	for _, h := range t.hosts[folder] {
		out = append(out, managerItem{host: h.ID})
	}
	return out
}

// rowOf is the row showing it, as the folders open now; -1 for none.
func (t *managerTree) rowOf(it managerItem) int {
	row := 0
	var walk func(items []managerItem) bool
	walk = func(items []managerItem) bool {
		for _, x := range items {
			if x == it {
				return true
			}
			row++
			if !x.isHost() && t.m.tree.Open.Has(x) && walk(t.children(x)) {
				return true
			}
		}
		return false
	}
	if walk(t.roots()) {
		return row
	}
	return -1
}

func sortDir(n int, s ui.SortOrder) int {
	if s.Descending {
		return -n
	}
	return n
}

// sortHosts sorts hosts by the column of s, keeping the user's order
// where they are the same, and for no column.
func sortHosts(hosts []*config.Host, s ui.SortOrder) []*config.Host {
	text := func(h *config.Host) string {
		switch s.Column {
		case "name":
			return h.Title()
		case "host":
			return h.Addr
		case "user":
			return h.User
		case "notes":
			return h.Notes
		}
		return ""
	}
	if s.Column == "" {
		return hosts
	}
	slices.SortStableFunc(hosts, func(x, y *config.Host) int {
		if s.Column == "port" {
			return sortDir(cmp.Compare(x.PortOr22(), y.PortOr22()), s)
		}
		return sortDir(strings.Compare(strings.ToLower(text(x)), strings.ToLower(text(y))), s)
	})
	return hosts
}

func managerColumns() []ui.TableColumn {
	return []ui.TableColumn{
		{ID: "name", Title: locales.HostColName(), Width: 230, MinWidth: 140, Sortable: true},
		{ID: "host", Title: locales.HostColHost(), Width: 160, MinWidth: 80, Sortable: true},
		{ID: "port", Title: locales.HostColPort(), Width: 64, MinWidth: 48, Align: ui.End, Sortable: true},
		{ID: "user", Title: locales.HostColUser(), Width: 110, MinWidth: 60, Sortable: true},
		{ID: "notes", Title: locales.HostColNotes(), MinWidth: 80, Sortable: true},
	}
}

// folderLabel is the folder's path, as the filter and the menus show it.
func (a *App) folderLabel(id string) string {
	var names []string
	for _, f := range a.hosts.FolderPath(id) {
		names = append(names, f.Name)
	}
	return strings.Join(names, " / ")
}

// allFolders are the folders, each after the one it is in.
func (a *App) allFolders() []*config.Folder {
	var out []*config.Folder
	var walk func(parent string)
	walk = func(parent string) {
		for _, f := range a.hosts.Subfolders(parent) {
			out = append(out, f)
			walk(f.ID)
		}
	}
	walk("")
	return out
}

// managerView is the manager's window: the toolbar, the tree, and the
// setting under it.
func (a *App) managerView(c *ui.Context) {
	m := &a.manager
	if m.filter != "" && a.hosts.Folder(m.filter) == nil {
		m.filter = ""
	}
	var later []func() // what changes the tree, once it is built
	ui.Column(c).Fill().Children(func() {
		a.managerToolbar(c)
		ui.Column(c).Grow(1).MinHeight(0).Padding(0, 10).Children(func() {
			a.managerTable(c, &later)
		})
		ui.Row(c).Gap(12).Padding(8, 12).AlignItems(ui.Center).Children(func() {
			closeAfter := !a.settings.KeepManagerOpen
			if ui.Checkbox(c, &closeAfter, locales.CloseAfterConnect()).Changed() {
				a.changeSettings(func() { a.settings.KeepManagerOpen = !closeAfter })
			}
			ui.Spacer(c)
			if n := m.sel.Len(); n > 1 {
				ui.Text(c, locales.SelectedCount(n)).TextColor(theme.TextMuted).SingleLine()
			}
			if m.saveErr != nil {
				ui.Text(c, m.saveErr()).TextColor(theme.Danger).SingleLine().MinWidth(0)
			} else if m.notice != nil {
				ui.Text(c, m.notice()).TextColor(theme.TextMuted).SingleLine().MinWidth(0)
			}
		})
	})
	for _, fn := range later {
		fn()
	}
	a.managerPromptView(c, m)
	a.managerQuestionView(c, m)
}

func (a *App) managerToolbar(c *ui.Context) {
	m := &a.manager
	ui.Row(c).Gap(10).Padding(8, 10).AlignItems(ui.Center).Children(func() {
		ui.Toolbar(c, func() {
			// A tool shows its icon, and short when it is not "".
			toolText := func(icon, label, short string) ui.Element {
				b := ui.Button(c, "").Label(label).Tooltip(label)
				return b.Children(func() {
					ui.Icon(c, icons.Get(icon)).FontSize(15).TextColor(theme.TextMuted)
					if short != "" {
						ui.Text(c, short).SingleLine()
					}
				})
			}
			tool := func(icon, label string, text bool) ui.Element {
				if text {
					return toolText(icon, label, label)
				}
				return toolText(icon, label, "")
			}
			if tool("plus", locales.NewConnection(), true).Clicked() {
				a.newConnectionIn(m, a.treeTarget(m))
			}
			if tool("folder-plus", locales.NewFolder(), true).Clicked() {
				a.newFolderIn(m, a.treeTarget(m))
			}
			if tool("chevrons-down-up", locales.CollapseAll(), false).Clicked() {
				m.tree.Open.Clear()
			}
			if tool("chevrons-up-down", locales.ExpandAll(), false).Clicked() {
				for _, f := range a.hosts.Folders {
					m.tree.Open.Add(managerItem{folder: f.ID})
				}
			}
			// Short, as the toolbar has little room at the manager's size.
			if toolText("import", locales.ImportTitle(), locales.Import()).Clicked() {
				a.openImport()
			}
		}).Label(locales.ManagerTitle()).Grow(1).MinWidth(0)
		ui.Checkbox(c, &m.showDeleted, locales.ShowDeleted())
		labels, ids := []string{locales.FilterAll()}, []string{""}
		chosen := labels[0]
		for _, f := range a.allFolders() {
			label := a.folderLabel(f.ID)
			for n := 2; slices.Contains(labels, label); n++ {
				label = a.folderLabel(f.ID) + " (" + strconv.Itoa(n) + ")"
			}
			labels, ids = append(labels, label), append(ids, f.ID)
			if f.ID == m.filter {
				chosen = label
			}
		}
		if ui.Select(c, &chosen, labels).Label(locales.FolderFilter()).Width(150).Changed() {
			m.filter = ids[max(slices.Index(labels, chosen), 0)]
		}
		search := ui.SearchField(c, &m.query).Placeholder(locales.SearchHosts()).Label(locales.SearchHosts()).Width(220)
		if search.Changed() {
			a.searchChanged(m)
		}
		if search.Shortcut(0, ui.KeyDown) {
			m.focus = true
		}
		if search.Submitted() {
			a.connectFound(m)
		}
	})
}

// searchChanged opens the folders of m holding what its search finds,
// and those open before it once it is cleared.
func (a *App) searchChanged(m *managerState) {
	t := a.newManagerTree(m)
	if !t.search {
		if m.searching {
			m.tree.Open.Clear()
			for _, it := range m.beforeSearch {
				m.tree.Open.Add(it)
			}
		}
		m.searching, m.beforeSearch = false, nil
		return
	}
	if !m.searching {
		m.searching, m.beforeSearch = true, slices.Collect(m.tree.Open.All())
	}
	for id := range t.matches {
		m.tree.Open.Add(managerItem{folder: id})
	}
	for _, it := range flatItems(t) {
		if it.isHost() {
			m.reveal(it)
			break
		}
	}
}

// flatItems are the items of the rows the tree shows.
func flatItems(t *managerTree) []managerItem {
	var out []managerItem
	var walk func(items []managerItem)
	walk = func(items []managerItem) {
		for _, x := range items {
			out = append(out, x)
			if !x.isHost() && t.m.tree.Open.Has(x) {
				walk(t.children(x))
			}
		}
	}
	walk(t.roots())
	return out
}

// connectFound connects the host chosen in m, as Enter in the search
// does.
func (a *App) connectFound(m *managerState) {
	if it, ok := m.chosen(); ok && it.isHost() {
		a.connectFrom(m, a.hosts.Host(it.host))
	}
}

// chosen is the item of the row chosen.
func (m *managerState) chosen() (managerItem, bool) {
	if m.row < 0 || m.row >= m.tree.Rows() {
		return managerItem{}, false
	}
	return m.tree.Item(m.row), true
}

// isChosen tells whether it is one of the rows chosen: the row m.row is,
// or another the user chose with Cmd-click (Ctrl-click) or Shift-click.
func (m *managerState) isChosen(it managerItem) bool { return m.sel.Has(it) }

// selectedItems are the rows chosen in the tree of m, in the order of its
// rows: none when it has no row chosen.
func (m *managerState) selectedItems() []managerItem {
	if m.sel.Len() == 0 {
		return nil
	}
	items := make([]managerItem, 0, m.sel.Len())
	for i := range m.tree.Rows() {
		if x := m.tree.Item(i); m.sel.Has(x) {
			items = append(items, x)
		}
	}
	return items
}

// menuItems are the items a menu opened on it acts on, in the order of the
// rows: the rows chosen, when it is one of several, else it alone.
func (m *managerState) menuItems(it managerItem) []managerItem {
	if !m.sel.Has(it) {
		return []managerItem{it}
	}
	if items := m.selectedItems(); len(items) > 1 {
		return items
	}
	return []managerItem{it}
}

// deleteTargets are what the Delete key deletes of the tree of m: the rows
// chosen, or, with none chosen, the row the keys are on.
func (m *managerState) deleteTargets(it managerItem) []managerItem {
	if items := m.selectedItems(); len(items) > 0 {
		return items
	}
	return []managerItem{it}
}

// itemsByKind splits the items of the tree of m into the folders and the
// hosts among them, the hosts once deleted apart from those not.
func (a *App) itemsByKind(items []managerItem) (folders []*config.Folder, live, deleted []*config.Host) {
	for _, it := range items {
		if it.isHost() {
			h := a.hosts.Host(it.host)
			if h == nil {
				continue
			}
			if h.Deleted() {
				deleted = append(deleted, h)
			} else {
				live = append(live, h)
			}
			continue
		}
		if f := a.hosts.Folder(it.folder); f != nil {
			folders = append(folders, f)
		}
	}
	return folders, live, deleted
}

// rowOfItem is the row showing it in the last frame, -1 for none.
func (m *managerState) rowOfItem(it managerItem) int {
	for i := range m.tree.Rows() {
		if m.tree.Item(i) == it {
			return i
		}
	}
	return -1
}

// treeTarget is the folder new hosts and folders go in: the folder
// chosen in m, the one of the host chosen, else the folder shown.
func (a *App) treeTarget(m *managerState) string {
	if it, ok := m.chosen(); ok {
		if !it.isHost() {
			return it.folder
		}
		if h := a.hosts.Host(it.host); h != nil {
			return a.folderOf(h)
		}
	}
	return m.filter
}

// treeFrame readies the tree of m for a frame, before it is built: it
// opens the folders holding the item m.pick reveals, and sets the list's
// choice, labels and dragging. It returns the row to choose, and scroll
// to, once the tree is built (finishTree), -1 for none.
func (a *App) treeFrame(c *ui.Context, m *managerState, t *managerTree) (choose int) {
	choose = -1
	if m.pick != nil {
		it := *m.pick
		m.pick = nil
		folder := it.folder
		if h := a.hosts.Host(it.host); it.isHost() && h != nil {
			folder = a.folderOf(h)
		} else if f := a.hosts.Folder(it.folder); f != nil {
			folder = f.Parent
		}
		path := a.hosts.FolderPath(folder)
		for _, f := range path {
			m.tree.Open.Add(managerItem{folder: f.ID})
		}
		if m.filter != "" && !slices.ContainsFunc(path, func(f *config.Folder) bool { return f.ID == m.filter }) {
			m.filter = ""
		}
		if row := t.rowOf(it); row >= 0 {
			// The list keeps the item it had chosen, where it goes, unless
			// the app chooses another row: none for this frame, then the
			// row, so that its choice is the app's however the rows moved.
			m.row, choose = -1, row
			m.sel.Clear()
			m.sel.Add(it)
			c.Invalidate()
		}
	}
	m.tree.List.Selected = &m.row
	m.tree.List.Selection = &m.sel
	m.tree.List.Label = func(row int) string { return a.managerTitle(m.tree.Item(row)) }
	m.tree.List.DragRows = func(rows []int) any {
		var items managerDrag
		for _, r := range rows {
			items = append(items, m.tree.Item(r))
		}
		return items
	}
	return choose
}

// treeDropZone makes the elements it is given take the rows of a tree
// dropped on them into folder, once the tree of m is built; over is set
// to the item of the element a drag is over.
func (a *App) treeDropZone(m *managerState, later *[]func(), over *managerItem) func(e ui.Element, it managerItem, folder string) {
	return func(e ui.Element, it managerItem, folder string) {
		if items, ok := ui.Drop[managerDrag](e); ok {
			*later = append(*later, func() { a.moveItems(m, items, folder) })
		}
		if _, ok := ui.DragOver[managerDrag](e); ok {
			*over = it
		}
	}
}

// finishTree ends the frame of the tree of m, once tree is built: it
// chooses the row treeFrame returned, gives the tree the focus m asked
// for, and does what Enter, a double click, Delete and F2 do on the row
// chosen.
func (a *App) finishTree(c *ui.Context, m *managerState, tree ui.Element, choose int, later *[]func()) {
	if choose >= 0 {
		m.row = choose
		m.tree.List.ScrollIntoView(choose)
	}
	if m.focus && m.tree.List.Focus(c) {
		m.focus = false
	}
	it, ok := m.chosen()
	if !ok {
		return
	}
	switch {
	case tree.Submitted():
		if it.isHost() {
			h := a.hosts.Host(it.host)
			*later = append(*later, func() { a.connectFrom(m, h) })
		} else if m.tree.Open.Has(it) {
			m.tree.Open.Remove(it)
		} else {
			m.tree.Open.Add(it)
		}
	case m.tree.List.Shortcut(c, 0, ui.KeyDelete), m.tree.List.Shortcut(c, ui.Cmd, ui.KeyBackspace):
		*later = append(*later, func() { a.deleteItems(m, m.deleteTargets(it)) })
	case m.tree.List.Shortcut(c, 0, ui.KeyF2):
		*later = append(*later, func() { a.renameItem(m, it) })
	}
}

func (a *App) managerTable(c *ui.Context, later *[]func()) {
	m := &a.manager
	t := a.newManagerTree(m)
	choose := a.treeFrame(c, m, t)
	over := managerItem{}
	m.tree.List.Sort = &m.sort
	m.tree.List.CellMenu = func(menu *ui.Menu, row, _ int) {
		if row < 0 || row >= m.tree.Rows() {
			return
		}
		*later = append(*later, func() { m.row = row })
		a.managerItemMenu(c, m, menu, m.tree.Item(row), later)
	}
	// A drop on a folder's row goes into the folder, on a host's into its
	// folder, and past the rows to the top of what the tree shows.
	dropZone := a.treeDropZone(m, later, &over)
	table := ui.OutlineTable(c, &m.tree, managerColumns(), t.roots(), t.children, func(it managerItem, col int) {
		chosen := m.isChosen(it)
		// The cell's padding included, for drops to land on the row.
		padY, padX := theme.Space(1.5), theme.Space(2.5)
		cell := ui.Row(c).Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).
			Margin(-padY, -padX, -padY, 0).Padding(padY, padX, padY, 0)
		if col > 0 {
			cell.Margin(-padY, -padX).Padding(padY, padX)
		}
		if it == m.over && it != (managerItem{}) {
			cell.Background(theme.Accent.Alpha(0.14))
		}
		if !it.isHost() {
			f := a.hosts.Folder(it.folder)
			if f == nil {
				return
			}
			dropZone(cell, it, f.ID)
			cell.Children(func() {
				if col == 0 {
					ui.Icon(c, icons.Get("folder")).FontSize(15).TextColor(folderColor)
					ui.Text(c, f.Name).SingleLine().MinWidth(0)
				}
			})
			return
		}
		h := a.hosts.Host(it.host)
		if h == nil {
			return
		}
		dropZone(cell, it, a.folderOf(h))
		color := theme.Text
		if h.Deleted() {
			// Red, as a deleted host is not to be mistaken for one that
			// connects; the row chosen is the accent's, where red does not
			// read, so its text is AccentText with the trash icon to tell
			// it apart.
			color = theme.Danger
			if chosen {
				color = theme.AccentText
			}
		} else if chosen {
			color = theme.AccentText
		}
		cell.Children(func() {
			text := func(s string) {
				ui.Text(c, s).SingleLine().TextColor(color).MinWidth(0)
			}
			switch col {
			case 0:
				icon := hostIcon(h)
				if h.Deleted() {
					icon = "trash-2"
				}
				ui.Icon(c, icons.Get(icon)).FontSize(14).TextColor(color.Alpha(0.75))
				text(h.Title())
				hostRouteMark(c, h, color.Alpha(0.7), a.hostRouteLine(h))
			case 1:
				text(h.Addr)
			case 2:
				ui.Spacer(c)
				text(strconv.Itoa(h.ProtocolPort()))
			case 3:
				text(h.User)
			case 4:
				notes, _, _ := strings.Cut(h.Notes, "\n")
				text(notes)
			}
		})
		if h.Deleted() {
			cell.Tooltip(locales.DeletedAt(h.DeletedAt.Local().Format("2006-01-02 15:04")))
		} else {
			cell.Tooltip(a.hostTooltip(h))
		}
	}).Grow(1).Border(1, theme.Border).Radius(4)
	dropZone(table, managerItem{}, m.filter)
	m.over = over
	table.Children(func() {
		if t.search && len(t.roots()) == 0 {
			widgets.Muted(c, locales.NoMatchingHosts()).Padding(12)
		} else if len(a.hosts.Hosts) == 0 && len(a.hosts.Folders) == 0 {
			widgets.Muted(c, locales.ManagerEmpty()).Padding(12)
		}
	})
	a.newItemsMenu(table, m, m.filter, later)
	a.finishTree(c, m, table, choose, later)
}

// newItemsMenu is the context menu of the room past a tree's rows: a new
// host or folder in folder.
func (a *App) newItemsMenu(e ui.Element, m *managerState, folder string, later *[]func()) {
	e.ContextMenu(func(menu *ui.Menu) {
		if menu.Item(locales.NewConnection()).Chosen() {
			*later = append(*later, func() { a.newConnectionIn(m, folder) })
		}
		if menu.Item(locales.NewFolder()).Chosen() {
			*later = append(*later, func() { a.newFolderIn(m, folder) })
		}
	})
}

// managerTitle is the name the row of it shows.
func (a *App) managerTitle(it managerItem) string {
	if h := a.hosts.Host(it.host); it.isHost() && h != nil {
		return h.Title()
	}
	if f := a.hosts.Folder(it.folder); f != nil {
		return f.Name
	}
	return ""
}

// managerItemMenu is the context menu of a row of the tree of m: of the one
// row, or of the rows chosen when it is one of several.
func (a *App) managerItemMenu(c *ui.Context, m *managerState, menu *ui.Menu, it managerItem, later *[]func()) {
	if items := m.menuItems(it); len(items) > 1 {
		a.managerItemsMenu(c, m, menu, items, later)
		return
	}
	do := func(fn func()) { *later = append(*later, fn) }
	if !it.isHost() {
		f := a.hosts.Folder(it.folder)
		if f == nil {
			return
		}
		if menu.Item(locales.ConnectAll()).Disabled(len(a.folderHosts(m, f.ID)) == 0).Chosen() {
			do(func() { a.connectAll(m, f.ID) })
		}
		menu.Separator()
		if menu.Item(locales.NewConnection()).Chosen() {
			do(func() { a.newConnectionIn(m, f.ID) })
		}
		if menu.Item(locales.NewSubfolder()).Chosen() {
			do(func() { a.newFolderIn(m, f.ID) })
		}
		menu.Separator()
		if menu.Item(locales.Rename()).Shortcut(0, ui.KeyF2).Chosen() {
			do(func() { a.renameItem(m, it) })
		}
		a.moveMenu(m, menu, managerDrag{it}, do)
		menu.Separator()
		if menu.Item(locales.Delete()).Shortcut(0, ui.KeyDelete).Chosen() {
			do(func() { a.deleteItem(m, it) })
		}
		return
	}
	h := a.hosts.Host(it.host)
	if h == nil {
		return
	}
	if h.Deleted() {
		if menu.Item(locales.Restore()).Chosen() {
			do(func() { a.restoreHost(m, h) })
		}
		if menu.Item(locales.DeleteForever()).Chosen() {
			do(func() { a.deleteItem(m, it) })
		}
		menu.Separator()
		if menu.Item(locales.CopyHost()).Chosen() {
			c.WriteClipboard(h.Addr)
		}
		return
	}
	if menu.Item(locales.Connect()).Chosen() {
		do(func() { a.connectFrom(m, h) })
	}
	if menu.Item(locales.Edit()).Chosen() {
		do(func() { a.editFrom(m, h) })
	}
	if menu.Item(locales.Duplicate()).Chosen() {
		do(func() { a.duplicateHost(m, h) })
	}
	if menu.Item(locales.Rename()).Shortcut(0, ui.KeyF2).Chosen() {
		do(func() { a.renameItem(m, it) })
	}
	a.moveMenu(m, menu, managerDrag{it}, do)
	menu.Separator()
	if menu.Item(locales.CopyHost()).Chosen() {
		c.WriteClipboard(h.Addr)
	}
	menu.Separator()
	if menu.Item(locales.Delete()).Shortcut(0, ui.KeyDelete).Chosen() {
		do(func() { a.deleteItem(m, it) })
	}
}

// managerItemsMenu is the context menu of several rows of the tree of m:
// each item does what it does on one row, to the rows chosen.
func (a *App) managerItemsMenu(c *ui.Context, m *managerState, menu *ui.Menu, items []managerItem, later *[]func()) {
	do := func(fn func()) { *later = append(*later, fn) }
	folders, live, deleted := a.itemsByKind(items)
	if len(deleted) == len(items) {
		// Deleted hosts alone: as the menu of one of them.
		if menu.Item(locales.Restore()).Chosen() {
			do(func() { a.restoreHosts(m, deleted) })
		}
		if menu.Item(locales.DeleteForever()).Shortcut(0, ui.KeyDelete).Chosen() {
			do(func() { a.deleteItems(m, items) })
		}
		menu.Separator()
		if menu.Item(locales.CopyHost()).Chosen() {
			c.WriteClipboard(hostAddrs(deleted))
		}
		return
	}
	if len(live) > 0 {
		if menu.Item(locales.ConnectSelected(len(live))).Chosen() {
			do(func() { a.connectSelected(m, live) })
		}
	}
	if len(deleted) > 0 {
		if menu.Item(locales.Restore()).Chosen() {
			do(func() { a.restoreHosts(m, deleted) })
		}
	}
	a.moveMenu(m, menu, managerDrag(items), do)
	if len(live)+len(deleted) > 0 {
		if menu.Item(locales.CopyHost()).Chosen() {
			c.WriteClipboard(hostAddrs(a.hostsOf(items)))
		}
	}
	menu.Separator()
	if len(folders)+len(live) > 0 {
		if menu.Item(locales.Delete()).Shortcut(0, ui.KeyDelete).Chosen() {
			do(func() { a.deleteItems(m, items) })
		}
	}
}

// hostsOf are the hosts of items, in their order.
func (a *App) hostsOf(items []managerItem) []*config.Host {
	var out []*config.Host
	for _, it := range items {
		if h := a.hosts.Host(it.host); it.isHost() && h != nil {
			out = append(out, h)
		}
	}
	return out
}

// hostAddrs are the addresses of hosts, one per line, as Copy host copies
// several.
func hostAddrs(hosts []*config.Host) string {
	addrs := make([]string, 0, len(hosts))
	for _, h := range hosts {
		addrs = append(addrs, h.Addr)
	}
	return strings.Join(addrs, "\n")
}

// moveMenu is the submenu moving items to another folder, in the tree of m:
// the folder they are all in, and a folder among them or inside one, are
// no place to move them to.
func (a *App) moveMenu(m *managerState, menu *ui.Menu, items managerDrag, do func(func())) {
	here := map[string]bool{}   // the folders the items are in
	inside := map[string]bool{} // the folders moved, and those inside them
	for _, it := range items {
		folder := ""
		if h := a.hosts.Host(it.host); it.isHost() && h != nil {
			folder = a.folderOf(h)
		} else if f := a.hosts.Folder(it.folder); f != nil {
			folder = f.Parent
			if a.hosts.Folder(folder) == nil {
				folder = ""
			}
			for _, g := range a.hosts.FolderPath(f.ID) {
				inside[g.ID] = true
			}
		}
		here[folder] = true
	}
	// There, when one of them is somewhere else, they all move; when they
	// are all there, they stay.
	moves := func(folder string) bool { return len(here) > 1 || !here[folder] }
	menu.Submenu(locales.MoveToFolder(), func(menu *ui.Menu) {
		if menu.Item(locales.TopLevel()).ID("").Disabled(!moves("")).Chosen() {
			do(func() { a.moveItems(m, items, "") })
		}
		for _, f := range a.allFolders() {
			if menu.Item(a.folderLabel(f.ID)).ID(f.ID).Disabled(!moves(f.ID) || inside[f.ID]).Chosen() {
				do(func() { a.moveItems(m, items, f.ID) })
			}
		}
	})
}

// saveFromManager saves the hosts the manager changed, saying so in the
// manager when it fails, and shows the change in every window.
func (a *App) saveFromManager() { a.saveFromTree(&a.manager) }

// saveFromTree saves the hosts the tree of m changed, saying so under it
// when it fails, and shows the change in every window: the manager and
// the Connections page read the same hosts.
func (a *App) saveFromTree(m *managerState) {
	m.saveErr = nil
	if err := a.saveHosts(a.hosts); err != nil {
		m.saveErr = func() string { return locales.ErrSaveFailed(err.Error()) }
	}
	a.redraw()
}

// connectFrom opens a session to h from the tree of m: from the manager
// as connectFromManager does; from the Connections page as the start
// page does, in the new tab selected, the page staying where it is.
func (a *App) connectFrom(m *managerState, h *config.Host) {
	if m.win == WindowManager {
		a.connectFromManager(h)
		return
	}
	if h == nil || h.Deleted() {
		return
	}
	a.openSession(h)
	a.redraw()
}

// editFrom opens the connection editor on h from the tree of m: modal to
// the manager, or a child of the main window from the Connections page.
// Saving shows the host in that tree.
func (a *App) editFrom(m *managerState, h *config.Host) {
	a.openEditorAs(h, h.Kind(), m.win, "", a.editorTree(m))
}

// editorTree is m as the editor's tree: nil for the manager's, its
// default.
func (a *App) editorTree(m *managerState) *managerState {
	if m == &a.manager {
		return nil
	}
	return m
}

// connectFromManager opens a session to h in the main window, in its new
// tab when one is selected, and brings the main window forward, closing
// the manager unless the user keeps it open.
func (a *App) connectFromManager(h *config.Host) {
	if h == nil || h.Deleted() {
		return
	}
	if !a.settings.KeepManagerOpen {
		a.closeWindow(WindowManager)
	}
	a.openSession(h)
	a.plat.FocusWindow(WindowMain)
	a.redraw()
}

// newConnectionIn asks what kind of connection to add in folder, from the
// tree of m, then opens its editor: modal to the manager, or a child of
// the main window.
func (a *App) newConnectionIn(m *managerState, folder string) {
	a.chooseConnection(m.win, folder, a.editorTree(m))
}

// newFolderIn asks for the name of a folder to make in parent, in the
// window of the tree of m.
func (a *App) newFolderIn(m *managerState, parent string) {
	m.prompt = &managerPrompt{title: locales.NewFolder, name: locales.NewFolder(), ok: func(name string) {
		f := a.hosts.AddFolder(name, parent)
		m.reveal(managerItem{folder: f.ID})
		a.saveFromTree(m)
	}}
}

// renameItem asks for a new name of the folder or host, in the window of
// the tree of m.
func (a *App) renameItem(m *managerState, it managerItem) {
	if h := a.hosts.Host(it.host); it.isHost() && h != nil {
		m.prompt = &managerPrompt{title: locales.RenameConnection, name: h.Name, optional: true, ok: func(name string) {
			h.Name = name
			a.saveFromTree(m)
		}}
		return
	}
	if f := a.hosts.Folder(it.folder); f != nil {
		m.prompt = &managerPrompt{title: locales.RenameFolder, name: f.Name, ok: func(name string) {
			f.Name = name
			a.saveFromTree(m)
		}}
	}
}

// deleteItem deletes a folder, asking first, as its contents move to the
// folder it is in; moves a host to the deleted ones; and deletes a
// deleted host for good, asking first. It asks in the window of the
// tree of m. The Connections page asks before a host goes to the deleted
// ones too, as it does not list them to restore.
func (a *App) deleteItem(m *managerState, it managerItem) {
	if !it.isHost() {
		f := a.hosts.Folder(it.folder)
		if f == nil {
			return
		}
		body := locales.DeleteFolderBodyTop
		if path := a.hosts.FolderPath(f.ID); len(path) > 1 {
			parent := path[len(path)-2]
			body = func() string { return locales.DeleteFolderBody(parent.Name) }
		}
		title := func() string { return locales.DeleteFolderTitle(f.Name) }
		m.question = &managerQuestion{title: title, body: body, ok: locales.Delete, yes: func() {
			a.hosts.RemoveFolder(f.ID)
			a.saveFromTree(m)
		}}
		return
	}
	h := a.hosts.Host(it.host)
	if h == nil {
		return
	}
	// The hosts h is the jump host of cannot connect without it.
	users := a.jumpUsers(h)
	switch {
	case h.Deleted():
		title := func() string { return locales.DeleteForeverTitle(h.Title()) }
		body := func() string {
			if len(users) > 0 {
				return locales.DeleteForeverBody() + " " + locales.JumpHostInUseForever(a.hostTitles(users))
			}
			return locales.DeleteForeverBody()
		}
		m.question = &managerQuestion{title: title, body: body, ok: locales.DeleteForever, yes: func() {
			a.deleteHostForever(h)
		}}
	case len(users) > 0 || m.win != WindowManager:
		title := func() string { return locales.DeleteHostTitle(h.Title()) }
		body := func() string {
			var parts []string
			if m.win != WindowManager {
				parts = append(parts, locales.DeleteHostBody())
			}
			if len(users) > 0 {
				parts = append(parts, locales.JumpHostInUse(a.hostTitles(users)))
			}
			return strings.Join(parts, " ")
		}
		m.question = &managerQuestion{title: title, body: body, ok: locales.Delete, yes: func() {
			a.hosts.SoftDelete(h.ID, time.Now())
			a.saveFromTree(m)
		}}
	default:
		a.hosts.SoftDelete(h.ID, time.Now())
		a.saveFromTree(m)
	}
}

// deleteItems deletes the items chosen in the tree of m, each as deleteItem
// deletes one: folders go, moving what they hold to the folder they are in;
// live hosts move to the deleted ones; and deleted hosts are deleted for
// good. It asks once, in the window of the tree, saying what each part does.
func (a *App) deleteItems(m *managerState, items []managerItem) {
	if len(items) == 1 {
		a.deleteItem(m, items[0])
		return
	}
	folders, live, deleted := a.itemsByKind(items)
	if len(folders)+len(live)+len(deleted) == 0 {
		return
	}
	// The hosts the deleted ones are the jump host of cannot connect
	// without them.
	users, usersForever := a.jumpUsersIn(live), a.jumpUsersIn(deleted)
	ok := locales.Delete
	if len(folders)+len(live) == 0 {
		ok = locales.DeleteForever
	}
	m.question = &managerQuestion{
		title: func() string { return locales.DeleteItemsTitle(len(items)) },
		body: func() string {
			var parts []string
			if n := len(folders); n > 0 {
				parts = append(parts, locales.DeleteItemsFolders(n))
			}
			if n := len(live); n > 0 {
				if m.win == WindowManager {
					parts = append(parts, locales.DeleteItemsHosts(n))
				} else {
					parts = append(parts, locales.DeleteItemsHostsPage(n))
				}
			}
			if n := len(deleted); n > 0 {
				parts = append(parts, locales.DeleteItemsForever(n))
			}
			if len(users) > 0 {
				parts = append(parts, locales.JumpHostInUse(a.hostTitles(users)))
			}
			if len(usersForever) > 0 {
				parts = append(parts, locales.JumpHostInUseForever(a.hostTitles(usersForever)))
			}
			return strings.Join(parts, " ")
		},
		ok: ok,
		yes: func() {
			for _, f := range folders {
				a.hosts.RemoveFolder(f.ID)
			}
			now := time.Now()
			for _, h := range live {
				a.hosts.SoftDelete(h.ID, now)
			}
			for _, h := range deleted {
				a.forgetHost(h)
			}
			m.sel.Clear()
			m.row = -1
			a.saveFromTree(m)
		},
	}
}

// jumpUsers are the hosts, not deleted, whose jump host is h, as the
// Proxy page of the editor sets it.
func (a *App) jumpUsers(h *config.Host) []*config.Host {
	var out []*config.Host
	for _, x := range a.hosts.Live() {
		if p := config.ProxyOf(x); x != h && p != nil && p.Kind == config.ProxyJump && p.JumpHost == h.ID {
			out = append(out, x)
		}
	}
	return out
}

// jumpUsersIn are the hosts, not deleted, whose jump host is one of hosts,
// leaving out those deleted here: they cannot connect without it.
func (a *App) jumpUsersIn(hosts []*config.Host) []*config.Host {
	var out []*config.Host
	for _, x := range a.hosts.Live() {
		p := config.ProxyOf(x)
		if p == nil || p.Kind != config.ProxyJump || slices.Contains(hosts, x) {
			continue
		}
		if h := a.hosts.Host(p.JumpHost); h != nil && slices.Contains(hosts, h) {
			out = append(out, x)
		}
	}
	return out
}

// hostTitles names hosts in a list, in the language shown.
func (a *App) hostTitles(hosts []*config.Host) string {
	var names []string
	for _, h := range hosts {
		names = append(names, "“"+h.Title()+"”")
	}
	return strings.Join(names, locales.ListSeparator())
}

// restoreHost brings a deleted host back, and chooses it in the tree of
// m.
func (a *App) restoreHost(m *managerState, h *config.Host) {
	a.hosts.Restore(h.ID)
	m.reveal(managerItem{host: h.ID})
	a.saveFromTree(m)
}

// restoreHosts brings deleted hosts back, and chooses the first of them in
// the tree of m.
func (a *App) restoreHosts(m *managerState, hosts []*config.Host) {
	for _, h := range hosts {
		a.hosts.Restore(h.ID)
	}
	if len(hosts) > 0 {
		m.reveal(managerItem{host: hosts[0].ID})
	}
	a.saveFromTree(m)
}

// deleteHostForever deletes h for good, with what the app keeps for it:
// every deletion of one host for good goes through here, so that what is
// kept elsewhere for the host, as its password in the system's keychain,
// goes with it. Sessions open to h keep it until they close.
func (a *App) deleteHostForever(h *config.Host) {
	a.forgetHost(h)
	a.saveFromManager()
}

// forgetHost deletes h for good, with what the app keeps for it, without
// saving the hosts: deleteHostForever does that for one, and deleteItems
// once for several.
func (a *App) forgetHost(h *config.Host) {
	a.hosts.Remove(h.ID)
	delete(a.passwords, h.ID)
	delete(a.passwords, legacyProxySecretKey(h.ID))
	a.deleteHostSecrets(h.ID)
	a.deleteHostHistory(h.ID)
}

// duplicateHost adds a copy of h after it, with its proxy or jump host,
// its tunnels and the passwords remembered for it, and chooses it in the
// tree of m.
func (a *App) duplicateHost(m *managerState, h *config.Host) {
	dup := h.Clone()
	dup.ID = config.NewHostID()
	for a.hosts.Host(dup.ID) != nil {
		dup.ID += "-"
	}
	dup.Name = locales.CopyOfName(h.Title())
	dup.LastConnectedAt, dup.DeletedAt, dup.CreatedAt = time.Time{}, time.Time{}, time.Now()
	i := slices.Index(a.hosts.Hosts, h)
	a.hosts.Hosts = slices.Insert(a.hosts.Hosts, i+1, dup)
	a.copyHostSecrets(h, dup)
	// The proxy's password is the saved proxy's, which the copy goes
	// through as the host does: it is not the copy's to keep.
	for from, to := range map[string]string{h.ID: dup.ID, legacyProxySecretKey(h.ID): legacyProxySecretKey(dup.ID)} {
		if pw, ok := a.passwords[from]; ok {
			a.passwords[to] = pw
		}
	}
	m.reveal(managerItem{host: dup.ID})
	a.saveFromTree(m)
}

// moveItems moves hosts and folders into folder, "" for the top level,
// showing them in the tree of m: it chooses the one moved, and leaves
// several chosen where they are, which the tree shows in the folder they
// went to. A folder does not go into itself, or into a folder inside it.
func (a *App) moveItems(m *managerState, items managerDrag, folder string) {
	if folder != "" && a.hosts.Folder(folder) == nil {
		return
	}
	path := a.hosts.FolderPath(folder)
	moved := false
	for _, it := range items {
		if h := a.hosts.Host(it.host); it.isHost() {
			if h != nil && a.folderOf(h) != folder {
				h.Folder, moved = folder, true
			}
			continue
		}
		f := a.hosts.Folder(it.folder)
		if f == nil || f.Parent == folder || slices.Contains(path, f) {
			continue
		}
		f.Parent, moved = folder, true
	}
	if !moved {
		return
	}
	if folder != "" {
		m.tree.Open.Add(managerItem{folder: folder})
	}
	if len(items) == 1 {
		m.reveal(items[0])
	}
	a.saveFromTree(m)
}

// managerPromptView asks for a name in the window of the tree of m.
func (a *App) managerPromptView(c *ui.Context, m *managerState) {
	p := m.prompt
	if p == nil {
		return
	}
	open := true
	ui.Modal(c, &open, func() {
		ui.Column(c).Width(360).Gap(12).Children(func() {
			ui.Text(c, p.title()).FontSize(15).Bold()
			name := strings.TrimSpace(p.name)
			submit := ui.TextInput(c, &p.name).Label(locales.FolderName()).AutoFocus().Submitted()
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, locales.Cancel()).Clicked() {
					open = false
				}
				if ui.PrimaryButton(c, locales.Ok()).Disabled(name == "" && !p.optional).Clicked() {
					submit = true
				}
			})
			if submit && (name != "" || p.optional) {
				open = false
				p.ok(name)
			}
		})
	})
	if !open && m.prompt == p {
		m.prompt = nil
	}
}

// managerQuestionView asks before deleting, in the window of the tree of
// m.
func (a *App) managerQuestionView(c *ui.Context, m *managerState) {
	q := m.question
	if q == nil {
		return
	}
	open := true
	ui.Modal(c, &open, func() {
		ui.Column(c).Width(400).Gap(12).Children(func() {
			ui.Text(c, q.title()).FontSize(15).Bold()
			ui.Text(c, q.body())
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, locales.Cancel()).Clicked() {
					open = false
				}
				if ui.PrimaryButton(c, q.ok()).Clicked() {
					open = false
					q.yes()
				}
			})
		})
	})
	if !open && m.question == q {
		m.question = nil
	}
}
