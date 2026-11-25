package app

import (
	"path"
	"slices"
	"strings"

	"finallyshell/internal/remotefs"
	"finallyshell/locales"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/pkg/sftp"
)

// fileClipFormat marks the system clipboard as holding what a file panel
// copied. It is the app's own format, so that files copied on this
// computer before don't win at Paste, and a copy made elsewhere drops the
// clip, as the clipboard holds one thing at a time.
const fileClipFormat transfer.Format = "application/x-finallyshell-file-clip"

// fileClip is what Copy took from a file panel: names in the folder dir of
// a session's server.
type fileClip struct {
	sess  *Session
	dir   string
	names []string
}

// copyNames copies the names in the remote folder dir to the clipboard, to
// paste into a folder of any session.
func (a *App) copyNames(c *ui.Context, s *Session, dir string, names []string) {
	if s.sftp == nil || dir == "" || len(names) == 0 {
		return
	}
	a.fileClip = &fileClip{sess: s, dir: dir, names: slices.Clone(names)}
	if c != nil {
		c.Services().WriteClipboardData(transfer.New(transfer.NewItem(
			transfer.Bytes(fileClipFormat, []byte(strings.Join(names, "\n"))))))
	}
}

// copyChosen copies the rows chosen in the file panel of s.
func (a *App) copyChosen(c *ui.Context, s *Session) {
	a.copyNames(c, s, s.files.cwd, s.files.chosenNames())
}

// clipAvailable reports whether what a panel copied can still be read: its
// session is open, with SFTP.
func (a *App) clipAvailable() bool {
	clip := a.fileClip
	return clip != nil && slices.Contains(a.sessions, clip.sess) && clip.sess.sftp != nil
}

// canPaste reports whether a paste into a file panel has anything to
// paste: files a panel copied, or files copied on this computer.
func (a *App) canPaste(c *ui.Context) bool {
	formats := c.Services().ClipboardFormats()
	if len(formats) == 0 || slices.Contains(formats, fileClipFormat) {
		return a.clipAvailable()
	}
	return slices.Contains(formats, transfer.FileList)
}

// clipboardFiles are the files copied on this computer, if the clipboard
// holds a file list, as Explorer and Finder write.
func clipboardFiles(c *ui.Context) []string {
	data := c.Services().ReadClipboardData(transfer.FileList)
	if len(data.Items()) == 0 {
		return nil
	}
	files, err := data.Files()
	if err != nil {
		return nil
	}
	return files
}

// pasteInto pastes into the remote folder dir what the clipboard holds:
// the files a panel copied, which are sent from the server that holds
// them, or files copied on this computer, which are uploaded.
func (a *App) pasteInto(c *ui.Context, s *Session, dir string) {
	if s.sftp == nil || dir == "" {
		return
	}
	formats := c.Services().ClipboardFormats()
	if len(formats) > 0 && !slices.Contains(formats, fileClipFormat) {
		a.fileClip = nil // copied elsewhere: what a panel copied is gone
		if files := clipboardFiles(c); len(files) > 0 {
			a.upload(s, files, dir)
		}
		return
	}
	clip := a.fileClip
	if clip == nil {
		return
	}
	if !a.clipAvailable() {
		a.fileClip = nil
		a.notify(locales.PasteUnavailable())
		return
	}
	a.copyInto(s, clip, dir)
}

// copyInto queues a copy of each name of clip into dir, sent through the
// app from the server that holds them, whichever session that is, so that
// it shows in the Transfers tab with the other transfers. A copy into the
// folder it comes from takes a name of its own, as Finder and Explorer
// give one, rather than being asked to replace itself.
func (a *App) copyInto(s *Session, clip *fileClip, dir string) {
	sc, src := s.sftp, clip.sess
	from := src.sftp
	inPlace := src == s && clip.dir == dir
	names := slices.Clone(clip.names)
	go func() {
		as := make([]string, len(names))
		for i, n := range names {
			as[i] = n
			if inPlace {
				as[i] = copyName(sc, dir, n)
			}
		}
		var taken []string
		if !inPlace {
			taken = remotefs.RemoteExisting(sc, dir, as)
		}
		a.post(func() {
			start := func() {
				for i, n := range names {
					a.enqueue(&transferJob{
						sess: s, sftp: sc, ssh: s.client, from: from, srcSess: src,
						dir: remoteCopy, src: path.Join(clip.dir, n), dstDir: dir, as: as[i],
					})
				}
			}
			if len(taken) > 0 {
				a.replace = &replaceQuestion{count: len(taken), dir: dir, yes: start}
				return
			}
			start()
		})
	}()
}

// copyName is the name a copy of name takes in dir, where name already
// is: the name with the copy marker of the locale before its extension,
// " (copy 2)" and so on when those are taken too.
func copyName(sc *sftp.Client, dir, name string) string {
	stem, ext := name, ""
	if e := path.Ext(name); e != name {
		stem, ext = strings.TrimSuffix(name, e), e
	}
	for n := 1; ; n++ {
		as := locales.CopyOfName(stem)
		if n > 1 {
			as = locales.CopyOfNameN(stem, n)
		}
		as += ext
		if _, err := sc.Lstat(path.Join(dir, as)); err != nil {
			return as
		}
	}
}
