package catalog

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"leaks-manager/internal/audiofile"
	"leaks-manager/internal/library"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

const (
	parallelDownloads = 2
	partialPrefix     = "download-"
	reportInterval    = 200 * time.Millisecond
	maxFinished       = 200 // finished downloads to keep in the list
)

// downloads runs the download queue. Its state lives only as long as the app.
type downloads struct {
	mu     sync.Mutex
	list   []*download // the oldest first
	nextID int64
	// revision counts the changes to the list and to its downloads.
	revision int64
	running  int
	closed   bool
	wg       sync.WaitGroup
	report   func([]models.CatalogDownload)
	timer    *time.Timer
}

// download is guarded by downloads.mu, except for the fields that never change.
type download struct {
	models.CatalogDownload
	changed bool

	song   song // doesn't change
	source source
	// album is what the sheet said about the song's album when the download was queued.
	album  library.NewCatalogAlbum
	ctx    context.Context
	cancel context.CancelFunc

	// staged is set while the download waits for the user to map artists.
	staged *stagedDownload
}

type stagedDownload struct {
	draft    models.SongImportDraft
	metadata library.SourceMetadata
	url      string
	format   audiofile.Format
}

func (d *downloads) init(report func([]models.CatalogDownload)) {
	d.report = report
}

func isActive(status models.CatalogDownloadStatus) bool {
	switch status {
	case models.DownloadQueued, models.DownloadRunning, models.DownloadImporting, models.DownloadNeedsArtists:
		return true
	}
	return false
}

// change marks a download for the next report. The caller holds d.mu.
func (d *downloads) change(item *download) {
	d.revision++
	item.changed, item.Revision = true, d.revision
	if d.report != nil && d.timer == nil && !d.closed {
		d.timer = time.AfterFunc(reportInterval, d.flush)
	}
}

func (d *downloads) flush() {
	d.mu.Lock()
	d.timer = nil
	var changed []models.CatalogDownload
	for _, item := range d.list {
		if item.changed {
			item.changed = false
			changed = append(changed, item.CatalogDownload)
		}
	}
	closed := d.closed
	d.mu.Unlock()
	if len(changed) > 0 && !closed {
		d.report(changed)
	}
}

func (d *downloads) set(item *download, update func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	update()
	d.change(item)
}

// Downloads lists the downloads since the app started.
func (c *Catalog) Downloads() models.CatalogDownloadList {
	c.downloads.mu.Lock()
	defer c.downloads.mu.Unlock()
	list := make([]models.CatalogDownload, len(c.downloads.list))
	for i, item := range c.downloads.list {
		list[i] = item.CatalogDownload
	}
	return models.CatalogDownloadList{Revision: c.downloads.revision, Downloads: list}
}

// Start queues songs. If one of their albums isn't mapped to a local album yet, it starts
// nothing and returns those albums, so the user is asked once for the whole batch.
func (c *Catalog) Start(ctx context.Context, in models.CatalogDownloadInput) (models.CatalogDownloadStart, error) {
	result := models.CatalogDownloadStart{UnmappedAlbums: []models.CatalogAlbum{}}
	s, err := c.source(ctx, in.Query.SourceID)
	if err != nil {
		return result, err
	}
	query := in.Query
	if len(in.SongKeys) > 0 {
		query = models.CatalogQuery{SourceID: s.id, GID: query.GID}
	}
	matches, t, index, err := c.match(ctx, s, query)
	if err != nil {
		return result, err
	}
	matches = slices.DeleteFunc(matches, func(m song) bool {
		return index.find(m) != nil || !slices.ContainsFunc(m.Links, isDownloadable) ||
			len(in.SongKeys) > 0 && !slices.Contains(in.SongKeys, m.Key)
	})
	if len(matches) == 0 {
		return result, nil
	}

	choices, err := c.lib.CatalogAlbumChoices(ctx, s.spreadsheetID)
	if err != nil {
		return result, err
	}
	unmapped := map[string]bool{}
	for _, m := range matches {
		if _, ok := choices[m.AlbumKey]; !ok && m.AlbumKey != "" {
			unmapped[m.AlbumKey] = true
		}
	}
	if len(unmapped) > 0 {
		albums, err := c.albumViews(ctx, s, t)
		if err != nil {
			return result, err
		}
		result.UnmappedAlbums = slices.DeleteFunc(albums, func(a models.CatalogAlbum) bool { return !unmapped[a.Key] })
		return result, nil
	}
	albums, err := c.newAlbums(ctx, s, t)
	if err != nil {
		return result, err
	}

	d := &c.downloads
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return result, errors.New("the app is closing")
	}
	// A sheet can list the same file twice, so active downloads count by link as well.
	active := map[string]bool{}
	activate := func(m song) {
		active[m.Key] = true
		for _, link := range m.Links {
			active[link] = isDownloadable(link)
		}
	}
	for _, item := range d.list {
		if item.source.spreadsheetID == s.spreadsheetID && isActive(item.Status) {
			activate(item.song)
		}
	}
	for _, m := range matches {
		if active[m.Key] || slices.ContainsFunc(m.Links, func(link string) bool { return active[link] }) {
			continue
		}
		activate(m)
		// A retry replaces the failed attempt.
		d.list = slices.DeleteFunc(d.list, func(item *download) bool {
			return item.SourceID == s.id && item.SongKey == m.Key && !isActive(item.Status)
		})
		d.nextID++
		item := &download{song: m, source: s, album: albums[m.AlbumKey], CatalogDownload: models.CatalogDownload{
			ID: d.nextID, SourceID: s.id, GID: query.GID, SongKey: m.Key, Title: cmp.Or(m.Title, "Unknown title"),
			Status: models.DownloadQueued, UnmappedArtists: []string{},
		}}
		// Not from the call's context: the download goes on after the call returns.
		item.ctx, item.cancel = context.WithCancel(context.WithoutCancel(ctx))
		d.list = append(d.list, item)
		d.change(item)
		result.Started++
	}
	d.trim()
	c.startNext()
	return result, nil
}

// trim forgets the oldest finished downloads. The caller holds d.mu.
func (d *downloads) trim() {
	finished := 0
	for _, item := range slices.Backward(d.list) {
		if !isActive(item.Status) {
			finished++
		}
	}
	d.list = slices.DeleteFunc(d.list, func(item *download) bool {
		if isActive(item.Status) || finished <= maxFinished {
			return false
		}
		finished--
		return true
	})
}

// startNext fills the free slots from the queue. The caller holds d.mu.
func (c *Catalog) startNext() {
	d := &c.downloads
	for _, item := range d.list {
		if d.running >= parallelDownloads || d.closed {
			return
		}
		if item.Status != models.DownloadQueued {
			continue
		}
		d.running++
		item.Status = models.DownloadRunning
		d.change(item)
		d.wg.Go(func() {
			c.run(item)
			d.mu.Lock()
			defer d.mu.Unlock()
			d.running--
			c.startNext()
		})
	}
}

// run downloads and imports one song.
func (c *Catalog) run(item *download) {
	staged, err := c.fetchSong(item)
	if err == nil && len(item.UnmappedArtists) > 0 {
		c.downloads.mu.Lock()
		if item.ctx.Err() == nil {
			item.staged, item.Status = staged, models.DownloadNeedsArtists
			c.downloads.change(item)
			c.downloads.mu.Unlock()
			return
		}
		c.downloads.mu.Unlock()
		storage.CleanupFiles(c.staticPath, []string{staged.draft.Filepath})
		err = item.ctx.Err()
	}
	var song models.Song
	var note string
	if err == nil {
		song, note, err = c.importSong(item, staged, nil)
	}
	c.finish(item, song, note, err)
}

func (c *Catalog) finish(item *download, song models.Song, note string, err error) {
	defer item.cancel()
	if err != nil && item.ctx.Err() == nil {
		slog.Warn("catalog download", "title", item.Title, "err", err)
	}
	c.downloads.set(item, func() {
		switch {
		case err == nil:
			item.Status, item.SongID, item.Note = models.DownloadDone, &song.ID, optional(note)
		case item.ctx.Err() != nil:
			item.Status = models.DownloadCancelled
		default:
			item.Status, item.Error = models.DownloadFailed, new(describeFailure(err))
			if i := slices.IndexFunc(item.song.Links, isDownloadable); i >= 0 {
				item.BrowserURL = &item.song.Links[i]
			}
		}
	})
}

func describeFailure(err error) string {
	if isNetworkError(err) {
		return "The host could not be reached. Check your internet connection and try again."
	}
	return err.Error()
}

// fetchSong tries the song's links in order until one gives a usable file, saves that file
// in uploads/songs and drafts the import.
func (c *Catalog) fetchSong(item *download) (*stagedDownload, error) {
	metadata, err := c.sourceMetadata(item)
	if err != nil {
		return nil, err
	}
	var failures []error
	for _, link := range item.song.Links {
		if !isDownloadable(link) {
			continue
		}
		relPath, filename, format, err := c.fetchFile(item, link)
		if err != nil {
			if item.ctx.Err() != nil {
				return nil, item.ctx.Err()
			}
			slog.Warn("catalog link", "url", link, "err", err)
			failures = append(failures, err)
			continue
		}
		draft, unmapped, err := c.lib.DraftDownload(item.ctx, filename, relPath, metadata)
		if err != nil {
			storage.CleanupFiles(c.staticPath, []string{relPath})
			return nil, err
		}
		if metadata.Title == "" && draft.Metadata.Title == nil {
			// Nobody knows the title, so the file's name has to do.
			draft.Metadata.Title = new(strings.TrimSuffix(filename, format.Ext))
		}
		c.downloads.set(item, func() { item.UnmappedArtists = nonNil(unmapped) })
		return &stagedDownload{draft: draft, metadata: metadata, url: link, format: format}, nil
	}
	if len(failures) == 0 {
		return nil, errors.New("the song has no link that the app can download from")
	}
	return nil, failures[0]
}

func (c *Catalog) fetchFile(item *download, link string) (relPath, filename string, format audiofile.Format, err error) {
	partial, err := os.CreateTemp(c.dir(), partialPrefix+"*")
	if err != nil {
		return "", "", format, err
	}
	partialPath := partial.Name()
	defer func() { os.Remove(partialPath) }() // fails harmlessly once the file is moved

	name, err := c.download(item.ctx, link, partial, func(received, total int64) {
		c.downloads.set(item, func() { item.Received, item.Total = received, total })
	})
	if err := errors.Join(err, partial.Close()); err != nil {
		return "", "", format, err
	}
	if format, partialPath, err = audiofile.Check(partialPath); err != nil {
		if errors.Is(err, audiofile.ErrWebPage) {
			err = errNeedsBrowser
		}
		return "", "", format, err
	}
	filename = audiofile.SafeName(name, format.Ext)
	if relPath, err = storage.Adopt(c.staticPath, storage.Songs, filename, partialPath); err != nil {
		return "", "", format, err
	}
	fullPath, err := storage.UploadsFilePath(c.staticPath, relPath)
	if err == nil {
		err = os.Chmod(fullPath, 0o644) // temporary files are private
	}
	return relPath, filename, format, err
}

// sourceMetadata collects what the sheet says about a song.
func (c *Catalog) sourceMetadata(item *download) (library.SourceMetadata, error) {
	s := item.song
	source, err := c.source(item.ctx, item.source.id)
	if err != nil {
		return library.SourceMetadata{}, err
	}
	return library.SourceMetadata{Title: s.Title, Artists: s.artists(source.mainArtist), Features: s.Features,
		Producers: s.Producers, Year: s.Year, AlbumKey: s.AlbumKey, NewAlbum: c.newAlbum(item)}, nil
}

// newAlbum describes the local album to create for a download. The sheet can be refreshed
// and its main artist changed in the meantime, so it prefers what is stored now.
func (c *Catalog) newAlbum(item *download) library.NewCatalogAlbum {
	source, err := c.source(item.ctx, item.source.id)
	if err != nil {
		return item.album
	}
	t, err := c.loadTab(item.ctx, source.id, item.GID)
	if err != nil || t == nil {
		return item.album
	}
	albums, err := c.newAlbums(item.ctx, source, t)
	if album, ok := albums[item.song.AlbumKey]; ok && err == nil {
		return album
	}
	return item.album
}

func (c *Catalog) importSong(item *download, staged *stagedDownload, artistMapping map[string]*int64) (models.Song, string, error) {
	if err := item.ctx.Err(); err != nil {
		storage.CleanupFiles(c.staticPath, []string{staged.draft.Filepath})
		return models.Song{}, "", err
	}
	c.downloads.set(item, func() { item.Status = models.DownloadImporting })
	staged.metadata.NewAlbum = c.newAlbum(item) // it may have waited for the user for long
	// From here on a cancellation comes too late.
	song, tagError, err := c.lib.ImportDownload(context.WithoutCancel(item.ctx), staged.draft, staged.metadata, artistMapping,
		library.CatalogOrigin{SpreadsheetID: item.source.spreadsheetID, SongKey: item.SongKey, URL: staged.url, Claims: item.song.claims()})
	note := ""
	switch {
	case err != nil || tagError == "":
	case !staged.format.CanTag:
		note = fmt.Sprintf("The app can't write tags to %s files, so the song's details are only in the library.",
			formatName(staged.format))
	default:
		note = "The song was added, but its tags could not be written: " + tagError
	}
	return song, note, err
}

func formatName(f audiofile.Format) string {
	switch f.Ext {
	case ".wav":
		return "WAV"
	case ".aiff":
		return "AIFF"
	}
	return "Opus"
}

// ResolveArtists continues the downloads that wait for unknown artists. The mapping has an
// existing artist's ID for each name, or null to create the artist. Downloads with a name
// that it lacks go on waiting.
func (c *Catalog) ResolveArtists(artistMapping map[string]*int64) {
	d := &c.downloads
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	for _, item := range d.list {
		if item.Status != models.DownloadNeedsArtists {
			continue
		}
		if slices.ContainsFunc(item.UnmappedArtists, func(name string) bool { _, ok := artistMapping[name]; return !ok }) {
			continue // it came up after the user was asked
		}
		staged := item.staged
		item.staged, item.Status = nil, models.DownloadImporting
		d.change(item)
		d.wg.Go(func() {
			song, note, err := c.importSong(item, staged, artistMapping)
			c.finish(item, song, note, err)
		})
	}
}

// dropStaged cancels a download that waits for the user. The caller holds d.mu.
func (c *Catalog) dropStaged(item *download) {
	storage.CleanupFiles(c.staticPath, []string{item.staged.draft.Filepath})
	item.staged, item.Status = nil, models.DownloadCancelled
	item.cancel()
	c.downloads.change(item)
}

// Cancel stops the given downloads, or all of them if there are none.
func (c *Catalog) Cancel(ids []int64) {
	c.cancelDownloads(func(d *download) bool { return len(ids) == 0 || slices.Contains(ids, d.ID) })
}

func (c *Catalog) cancelDownloads(match func(*download) bool) {
	d := &c.downloads
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, item := range d.list {
		if !match(item) {
			continue
		}
		switch item.Status {
		case models.DownloadQueued:
			item.Status = models.DownloadCancelled
			item.cancel()
			d.change(item)
		case models.DownloadNeedsArtists:
			c.dropStaged(item)
		case models.DownloadRunning:
			item.cancel()
		}
	}
}

// ClearFinished takes the finished downloads off the list.
func (c *Catalog) ClearFinished() {
	d := &c.downloads
	d.mu.Lock()
	defer d.mu.Unlock()
	d.list = slices.DeleteFunc(d.list, func(item *download) bool { return !isActive(item.Status) })
	d.revision++
}

func (c *Catalog) stopDownloads() {
	d := &c.downloads
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
	c.Cancel(nil)

	// An import that has begun must finish before the database closes. It is quick.
	done := make(chan struct{})
	go func() { d.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		slog.Warn("catalog downloads did not stop in time")
	}
}

func (c *Catalog) removePartialFiles() {
	files, _ := filepath.Glob(filepath.Join(c.dir(), partialPrefix+"*"))
	for _, file := range files {
		os.Remove(file)
	}
}
