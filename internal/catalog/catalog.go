package catalog

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"leaks-manager/internal/library"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

// Catalog is safe for concurrent use.
type Catalog struct {
	db           *sql.DB
	lib          *library.Library
	staticPath   string
	http         *http.Client
	stallTimeout time.Duration
	parsed       parsedTabs
	// writes serialises changes to the stored sheets and their artwork files.
	writes sync.Mutex

	downloads downloads
	upgrades  upgrades
	inspected inspections
}

// New returns a catalog over an open, migrated database. onDownloads receives the
// downloads that changed; it is called from other goroutines and may be nil.
// onUpgrades is the same for the check for better versions.
func New(conn *sql.DB, lib *library.Library, staticPath string, onDownloads func([]models.CatalogDownload), onUpgrades func(models.UpgradeCheck)) *Catalog {
	c := &Catalog{db: conn, lib: lib, staticPath: staticPath, http: newHTTPClient(), stallTimeout: stallTimeout}
	c.downloads.init(onDownloads)
	c.upgrades.report = onUpgrades
	c.upgrades.status = models.UpgradeCheck{State: models.UpgradeCheckIdle, Problems: []string{}}
	c.removePartialFiles() // from a crash
	c.CleanUpgrades(context.Background())
	return c
}

// Close cancels all downloads and the check for better versions, and deletes their partial
// files.
func (c *Catalog) Close() {
	c.stopUpgrades()
	c.stopDownloads()
}

// parsedTabs keeps recently used tabs decoded, since every page of songs needs one.
type parsedTabs struct {
	mu      sync.Mutex
	entries []parsedTab // the most recently used last
}

type parsedTab struct {
	sourceID int64
	gid      string
	hash     [sha256.Size]byte
	tab      *tab
}

func (p *parsedTabs) get(sourceID int64, gid, data string) (*tab, error) {
	const maxEntries = 8
	p.mu.Lock()
	defer p.mu.Unlock()
	hash := sha256.Sum256([]byte(data))
	i := slices.IndexFunc(p.entries, func(e parsedTab) bool { return e.sourceID == sourceID && e.gid == gid })
	var entry parsedTab
	if i >= 0 {
		entry = p.entries[i]
		p.entries = slices.Delete(p.entries, i, i+1)
	}
	if entry.tab == nil || entry.hash != hash {
		entry = parsedTab{sourceID, gid, hash, &tab{}}
		if err := json.Unmarshal([]byte(data), entry.tab); err != nil {
			return nil, err
		}
	}
	p.entries = append(p.entries, entry)
	if len(p.entries) > maxEntries {
		p.entries = slices.Delete(p.entries, 0, 1)
	}
	return entry.tab, nil
}

// --- Sources ---

func (c *Catalog) Sources(ctx context.Context) ([]models.CatalogSource, error) {
	all, err := c.sources(ctx)
	if err != nil {
		return nil, err
	}
	views := make([]models.CatalogSource, len(all))
	for i, s := range all {
		if views[i], err = c.view(ctx, s); err != nil {
			return nil, err
		}
	}
	return views, nil
}

// Preview reads what a sheet is called, so the user can check it before adding it.
func (c *Catalog) Preview(ctx context.Context, sheetURL string) (models.CatalogPreview, error) {
	spreadsheetID, _, err := parseSourceURL(sheetURL)
	var book workbook
	if err == nil {
		book, err = c.fetchWorkbook(ctx, spreadsheetID)
	}
	if err != nil {
		return models.CatalogPreview{Problem: asProblem(err)}, ctx.Err()
	}
	return models.CatalogPreview{Title: book.title, MainArtist: cmp.Or(book.artist, guessArtist(book.title)), TabCount: len(book.tabs)}, nil
}

// Add stores a sheet and fetches the tab that the link points to, or else the first one.
// Adding a sheet again updates its main artist.
func (c *Catalog) Add(ctx context.Context, sheetURL, mainArtist string) (models.CatalogSourceResult, error) {
	fail := func(err error) (models.CatalogSourceResult, error) {
		return models.CatalogSourceResult{Problem: asProblem(err)}, ctx.Err()
	}
	spreadsheetID, gid, err := parseSourceURL(sheetURL)
	if err != nil {
		return fail(err)
	}
	book, err := c.fetchWorkbook(ctx, spreadsheetID)
	if err != nil {
		return fail(err)
	}
	if !slices.ContainsFunc(book.tabs, func(t workbookTab) bool { return t.gid == gid }) {
		gid = book.tabs[0].gid
	}
	var id int64
	err = c.inTx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx,
			`INSERT INTO catalog_sources (spreadsheet_id, title, main_artist, created_at) VALUES (?, ?, ?, ?)
			 ON CONFLICT (spreadsheet_id) DO UPDATE SET main_artist = excluded.main_artist RETURNING id`,
			spreadsheetID, cmp.Or(book.title, "Untitled sheet"), strings.TrimSpace(mainArtist), time.Now().Unix()).Scan(&id)
		if err != nil {
			return err
		}
		return saveWorkbook(ctx, tx, id, book)
	})
	if err != nil {
		return models.CatalogSourceResult{}, err
	}
	return c.Refresh(ctx, id, gid)
}

func (c *Catalog) SetMainArtist(ctx context.Context, sourceID int64, mainArtist string) error {
	_, err := c.db.ExecContext(ctx, `UPDATE catalog_sources SET main_artist = ? WHERE id = ?`,
		strings.TrimSpace(mainArtist), sourceID)
	return err
}

// Remove forgets a sheet. The songs downloaded from it stay in the library.
func (c *Catalog) Remove(ctx context.Context, sourceID int64) error {
	c.cancelDownloads(func(d *download) bool { return d.SourceID == sourceID })
	c.writes.Lock()
	defer c.writes.Unlock()
	if _, err := c.db.ExecContext(ctx, `DELETE FROM catalog_sources WHERE id = ?`, sourceID); err != nil {
		return err
	}
	c.removeUnusedArtwork(ctx)
	c.reviewAfterRefresh(ctx)
	return nil
}

// Refresh fetches a tab again. If that fails, the stored copy stays and the result says
// what went wrong.
func (c *Catalog) Refresh(ctx context.Context, sourceID int64, gid string) (models.CatalogSourceResult, error) {
	s, err := c.source(ctx, sourceID)
	if err != nil {
		return models.CatalogSourceResult{}, err
	}
	refreshErr := c.refresh(ctx, s, gid, true)
	c.reviewAfterRefresh(ctx)
	if err := ctx.Err(); err != nil {
		return models.CatalogSourceResult{}, err
	}
	if s, err = c.source(ctx, sourceID); err != nil { // the title may be new
		return models.CatalogSourceResult{}, err
	}
	view, err := c.view(ctx, s)
	result := models.CatalogSourceResult{Source: &view}
	if refreshErr != nil {
		slog.WarnContext(ctx, "refresh catalog", "source", sourceID, "tab", gid, "err", refreshErr)
		result.Problem = asProblem(refreshErr)
	}
	return result, err
}

// refresh can leave out new artwork, which takes far longer than the songs.
func (c *Catalog) refresh(ctx context.Context, s source, gid string, withArtwork bool) error {
	book, err := c.fetchWorkbook(ctx, s.spreadsheetID)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(book.tabs, func(t workbookTab) bool { return t.gid == gid }) {
		return &problemError{kind: models.CatalogMissing, message: "This tab is no longer in the sheet."}
	}
	fetched, err := c.fetchTab(ctx, s.spreadsheetID, gid)
	if err != nil {
		return err
	}
	previous, err := c.loadTab(ctx, s.id, gid)
	if err != nil {
		previous = nil // unreadable, so there is nothing to keep
	}
	if previous != nil && len(previous.Songs) > 0 && len(fetched.Songs) == 0 {
		return &problemError{kind: models.CatalogOther,
			message: "The sheet has no songs that the app can read anymore, so the last copy was kept."}
	}
	var artwork map[string]image
	if withArtwork {
		artwork = c.fetchAllArtwork(ctx, fetched.Albums)
	}
	defer func() {
		for _, image := range artwork {
			os.Remove(image.partialPath) // fails harmlessly once it is moved
		}
	}()

	c.writes.Lock()
	defer c.writes.Unlock()
	for i := range fetched.Albums {
		a := &fetched.Albums[i]
		if image, ok := artwork[a.Key]; ok {
			if a.Artwork, err = c.saveArtwork(image); err != nil {
				slog.WarnContext(ctx, "save catalog artwork", "album", a.Name, "err", err)
			}
		}
		if a.Artwork == "" && a.imageURL != "" && previous != nil { // failed this time
			if i := slices.IndexFunc(previous.Albums, func(p album) bool { return p.Key == a.Key }); i >= 0 {
				a.Artwork = previous.Albums[i].Artwork
			}
		}
	}
	err = c.inTx(ctx, func(tx *sql.Tx) error {
		if err := saveWorkbook(ctx, tx, s.id, book); err != nil {
			return err
		}
		return saveTab(ctx, tx, s.id, gid, fetched)
	})
	c.removeUnusedArtwork(ctx)
	return err
}

// image is a fetched image in a partial file. Its name comes from its content, so the tabs
// that show the same image share one file.
type image struct{ partialPath, name string }

// The most artwork that one refresh fetches.
const (
	maxImages       = 500
	maxArtworkBytes = 512 << 20
)

// fetchAllArtwork writes each image to disk as it arrives, because a sheet can have more of
// them than fit in memory.
func (c *Catalog) fetchAllArtwork(ctx context.Context, albums []album) map[string]image {
	const parallel = 6
	var (
		total  atomic.Int64
		mu     sync.Mutex
		wg     sync.WaitGroup
		images = map[string]image{}
		slots  = make(chan struct{}, parallel)
	)
	for _, a := range albums[:min(len(albums), maxImages)] {
		if a.imageURL == "" {
			continue
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			if total.Load() >= maxArtworkBytes {
				return
			}
			data, ext, err := c.fetchArtwork(ctx, a.imageURL)
			total.Add(int64(len(data)))
			var img image
			if err == nil {
				img, err = c.writePartialImage(data, ext)
			}
			if err != nil {
				slog.WarnContext(ctx, "fetch catalog artwork", "album", a.Name, "err", err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			images[a.Key] = img
		})
	}
	wg.Wait()
	return images
}

const artworkPrefix = "art-"

func (c *Catalog) writePartialImage(data []byte, ext string) (image, error) {
	file, err := os.CreateTemp(c.dir(), partialPrefix+"*")
	if err != nil {
		return image{}, err
	}
	_, err = file.Write(data)
	if err := errors.Join(err, file.Chmod(0o644), file.Close()); err != nil {
		os.Remove(file.Name())
		return image{}, err
	}
	sum := sha256.Sum256(data)
	return image{file.Name(), artworkPrefix + hex.EncodeToString(sum[:16]) + ext}, nil
}

// saveArtwork moves a fetched image to where the app serves it from. The caller holds
// c.writes, so no other refresh can take it for unused before the tab is saved.
func (c *Catalog) saveArtwork(img image) (string, error) {
	fullPath := filepath.Join(c.dir(), img.name)
	if _, err := os.Stat(fullPath); err != nil {
		if err := os.Rename(img.partialPath, fullPath); err != nil {
			return "", err
		}
	}
	return path.Join(storage.UploadsRoot, string(storage.Catalog), img.name), nil
}

func (c *Catalog) dir() string {
	return filepath.Join(c.staticPath, storage.UploadsRoot, string(storage.Catalog))
}

// removeUnusedArtwork deletes the images that no stored tab mentions. The caller holds
// c.writes.
func (c *Catalog) removeUnusedArtwork(ctx context.Context) {
	files, err := filepath.Glob(filepath.Join(c.dir(), artworkPrefix+"*"))
	if err != nil {
		return
	}
	for _, file := range files {
		var used bool
		err := c.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM catalog_tabs WHERE INSTR(data, ?) > 0)`,
			filepath.Base(file)).Scan(&used)
		if err != nil {
			return
		}
		if !used {
			os.Remove(file)
		}
	}
}

// --- Browsing ---

// Tab describes a stored tab and its albums. It is empty if the tab was never fetched.
func (c *Catalog) Tab(ctx context.Context, sourceID int64, gid string) (models.CatalogTabView, error) {
	view := models.CatalogTabView{Albums: []models.CatalogAlbum{}, Types: []string{}, Availabilities: []string{}, Qualities: []string{}}
	s, err := c.source(ctx, sourceID)
	if err != nil {
		return view, err
	}
	t, err := c.loadTab(ctx, sourceID, gid)
	if err != nil || t == nil {
		return view, err
	}
	if view.Albums, err = c.albumViews(ctx, s, t); err != nil {
		return view, err
	}
	view.SongCount = len(t.Songs)
	view.Types = commonValues(t.Songs, func(s song) string { return s.Type })
	view.Availabilities = commonValues(t.Songs, func(s song) string { return s.Availability })
	view.Qualities = commonValues(t.Songs, func(s song) string { return s.Quality })
	return view, nil
}

// commonValues lists the values of a field, the most frequent first.
func commonValues(songs []song, field func(song) string) []string {
	counts := map[string]int{}
	for _, s := range songs {
		if v := field(s); v != "" && !strings.Contains(v, "\n") {
			counts[v]++
		}
	}
	values := []string{}
	for v := range counts {
		values = append(values, v)
	}
	slices.SortFunc(values, func(a, b string) int {
		return cmp.Or(cmp.Compare(counts[b], counts[a]), cmp.Compare(a, b))
	})
	return values[:min(len(values), 40)]
}

// albumViews describes a tab's albums, with what other tabs of the sheet know about them.
func (c *Catalog) albumViews(ctx context.Context, s source, t *tab) ([]models.CatalogAlbum, error) {
	details, err := c.albumDetails(ctx, s.id, t)
	if err != nil {
		return nil, err
	}
	choices, err := c.lib.CatalogAlbumChoices(ctx, s.spreadsheetID)
	if err != nil {
		return nil, err
	}
	inLibrary, err := c.libraryIndex(ctx, s.spreadsheetID, t)
	if err != nil {
		return nil, err
	}
	local, err := c.lib.Albums(ctx)
	if err != nil {
		return nil, err
	}

	views := make([]models.CatalogAlbum, len(details))
	index := map[string]int{}
	for i, a := range details {
		index[a.Key] = i
		views[i] = models.CatalogAlbum{
			Key: a.Key, Name: a.Name, AltNames: nonNil(a.AltNames), Artists: nonNil(a.artists(s.mainArtist)),
			ExecProducers: nonNil(a.ExecProducers), Year: optional(a.Year), Label: optional(a.Label),
			Description: optional(a.Description), Timeline: optional(a.Timeline), ArtworkPath: optional(a.Artwork),
		}
		if id, ok := choices[a.Key]; ok {
			views[i].LocalAlbumID, views[i].CreatesAlbum = id, id == nil
		} else {
			views[i].SuggestedAlbumID = suggestAlbum(a, local)
		}
	}
	for _, s := range t.Songs {
		i, ok := index[s.AlbumKey]
		if !ok {
			continue
		}
		views[i].SongCount++
		if slices.ContainsFunc(s.Links, isDownloadable) {
			views[i].DownloadableCount++
		}
		if inLibrary.find(s) != nil {
			views[i].InLibraryCount++
		}
	}
	return views, nil
}

// albumDetails returns the tab's albums. Many tabs only name an album, so this fills in
// what is missing from the other stored tabs, such as the artwork.
func (c *Catalog) albumDetails(ctx context.Context, sourceID int64, t *tab) ([]album, error) {
	albums := slices.Clone(t.Albums)
	index := map[string]int{}
	for i, a := range albums {
		index[a.Key] = i
	}
	tabs, err := c.tabs(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	for _, info := range tabs {
		if info.HasSongs == nil || !*info.HasSongs {
			continue
		}
		other, err := c.loadTab(ctx, sourceID, info.GID)
		if err != nil {
			return nil, err
		}
		if other == nil || other == t {
			continue
		}
		for _, b := range other.Albums {
			i, ok := index[b.Key]
			if !ok {
				continue
			}
			a := &albums[i]
			a.Year = cmp.Or(a.Year, b.Year)
			a.Label = cmp.Or(a.Label, b.Label)
			a.Description = cmp.Or(a.Description, b.Description)
			a.Timeline = cmp.Or(a.Timeline, b.Timeline)
			a.Artwork = cmp.Or(a.Artwork, b.Artwork)
			if len(a.AltNames) == 0 {
				a.AltNames = b.AltNames
			}
			if len(a.With) == 0 {
				a.With = b.With
			}
			if len(a.ExecProducers) == 0 {
				a.ExecProducers = b.ExecProducers
			}
		}
	}
	return albums, nil
}

// libraryIndex finds the library song that a catalog song was downloaded as.
type libraryIndex struct{ byKey, byURL map[string]int64 }

// libraryIndex builds the index for the songs of a tab, which may be nil.
func (c *Catalog) libraryIndex(ctx context.Context, spreadsheetID string, t *tab) (libraryIndex, error) {
	index := libraryIndex{map[string]int64{}, map[string]int64{}}
	downloads, err := c.lib.CatalogDownloads(ctx, spreadsheetID)
	for _, d := range downloads {
		index.byKey[d.SongKey] = d.SongID
		index.byURL[d.URL] = d.SongID
	}
	if t == nil || len(downloads) == 0 {
		return index, err
	}
	// All links of a downloaded song lead to it, not only the one that was used. So a row
	// that lists the same file again is in the library too.
	for _, s := range t.Songs {
		id := index.find(s)
		if id == nil {
			continue
		}
		for _, link := range s.Links {
			if _, ok := index.byURL[link]; !ok && isDownloadable(link) {
				index.byURL[link] = *id
			}
		}
	}
	return index, err
}

// find also goes by link, because a song keeps its links when an editor corrects its name.
func (x libraryIndex) find(s song) *int64 {
	if id, ok := x.byKey[s.Key]; ok {
		return &id
	}
	for _, link := range s.Links {
		if id, ok := x.byURL[link]; ok {
			return &id
		}
	}
	return nil
}

const maxPageSize = 200

// Songs returns one page of the songs that match a query, in the order of the sheet.
func (c *Catalog) Songs(ctx context.Context, q models.CatalogQuery, limit, offset int) (models.CatalogSongPage, error) {
	page := models.CatalogSongPage{Songs: []models.CatalogSong{}}
	s, err := c.source(ctx, q.SourceID)
	if err != nil {
		return page, err
	}
	matches, t, index, err := c.match(ctx, s, q)
	if err != nil || t == nil {
		return page, err
	}
	names := map[string]string{}
	for _, a := range t.Albums {
		names[a.Key] = a.Name
	}
	page.Total = len(matches)
	for _, m := range matches {
		if index.find(m) == nil && slices.ContainsFunc(m.Links, isDownloadable) {
			page.DownloadableTotal++
		}
	}
	start := min(max(offset, 0), len(matches))
	end := min(start+min(max(limit, 0), maxPageSize), len(matches))
	for _, m := range matches[start:end] {
		artists, features := m.artists(s.mainArtist), []string{}
		if len(artists) == 0 {
			features = nonNil(m.Features)
		}
		page.Songs = append(page.Songs, models.CatalogSong{
			Key: m.Key, Title: m.Title, Artists: nonNil(artists), Features: features, Producers: nonNil(m.Producers),
			Engineers: nonNil(m.Engineers), AltTitles: nonNil(m.AltTitles), Markers: nonNil(m.Markers),
			AlbumKey: m.AlbumKey, AlbumName: names[m.AlbumKey], Section: m.Section, Notes: m.Notes, Length: m.Length,
			RecordedDate: m.Recorded, SurfacedDate: m.Surfaced, Type: m.Type, Availability: m.Availability,
			Quality: m.Quality, Links: catalogLinks(m.Links), LibrarySongID: index.find(m),
		})
	}
	return page, nil
}

// match returns the songs a query selects. The tab is nil if it was never fetched.
func (c *Catalog) match(ctx context.Context, s source, q models.CatalogQuery) ([]song, *tab, libraryIndex, error) {
	t, err := c.loadTab(ctx, s.id, q.GID)
	if err != nil || t == nil {
		return nil, nil, libraryIndex{}, err
	}
	index, err := c.libraryIndex(ctx, s.spreadsheetID, t)
	if err != nil {
		return nil, nil, index, err
	}
	words := strings.Fields(strings.ToLower(q.Search))
	var matches []song
	for _, m := range t.Songs {
		if q.AlbumKey != nil && m.AlbumKey != *q.AlbumKey ||
			q.Type != "" && m.Type != q.Type ||
			q.Availability != "" && m.Availability != q.Availability ||
			q.Quality != "" && m.Quality != q.Quality ||
			q.DownloadableOnly && !slices.ContainsFunc(m.Links, isDownloadable) ||
			q.HideInLibrary && index.find(m) != nil ||
			len(words) > 0 && !m.contains(words, s.mainArtist) {
			continue
		}
		matches = append(matches, m)
	}
	return matches, t, index, nil
}

// contains reports whether every word is somewhere in the song's names or notes.
func (s song) contains(words []string, mainArtist string) bool {
	parts := slices.Concat([]string{s.Title, s.Notes}, s.artists(mainArtist), s.Features, s.Producers, s.Engineers, s.AltTitles, s.Markers)
	text := strings.ToLower(strings.Join(parts, "\n"))
	return !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, w) })
}

// --- Album mapping ---

// ChooseAlbum sets which local album a catalog album's songs go to. Without an ID it is a
// new album, which the first successful download creates.
func (c *Catalog) ChooseAlbum(ctx context.Context, sourceID int64, gid, albumKey string, localAlbumID *int64) error {
	s, err := c.source(ctx, sourceID)
	if err != nil {
		return err
	}
	if localAlbumID == nil {
		t, err := c.loadTab(ctx, sourceID, gid)
		if err != nil {
			return err
		}
		if t == nil {
			return errors.New("this tab was not fetched yet")
		}
		albums, err := c.newAlbums(ctx, s, t)
		if err != nil {
			return err
		}
		album, ok := albums[albumKey]
		if !ok {
			return errors.New("the album is no longer in the sheet")
		}
		if len(album.Artists) == 0 {
			return library.ErrNoAlbumArtist
		}
	}
	return c.lib.ChooseCatalogAlbum(ctx, s.spreadsheetID, albumKey, localAlbumID)
}

// newAlbums describes the local album to create for each album of a tab, by key.
func (c *Catalog) newAlbums(ctx context.Context, s source, t *tab) (map[string]library.NewCatalogAlbum, error) {
	details, err := c.albumDetails(ctx, s.id, t)
	if err != nil {
		return nil, err
	}
	albums := make(map[string]library.NewCatalogAlbum, len(details))
	for _, a := range details {
		albums[a.Key] = library.NewCatalogAlbum{
			Name: a.Name, Artists: a.artists(s.mainArtist), Year: optional(a.Year), ArtworkPath: optional(a.Artwork),
		}
	}
	return albums, nil
}

// suggestAlbum returns the local album whose name is closest to a catalog album's, if any
// is close. "Pink Tape" is close to "Delta Pink Tape [V1]".
func suggestAlbum(a album, local []models.AlbumSummary) *int64 {
	const closeEnough = 0.6
	best, bestScore := (*int64)(nil), 0.0
	for _, l := range local {
		score := 0.0
		for i, name := range append([]string{a.Name}, a.AltNames...) {
			similarity := nameSimilarity(name, l.Name)
			if i > 0 {
				similarity *= 0.95 // prefer the real name
			}
			score = max(score, similarity)
		}
		if score >= closeEnough && score > bestScore {
			best, bestScore = &l.ID, score
		}
	}
	return best
}

// nameSimilarity is 1 for equal names, and otherwise the share of words they have in
// common. A number that only one name has sets sequels apart.
func nameSimilarity(a, b string) float64 {
	if nameKey(a) == nameKey(b) {
		return 1
	}
	wordsA, wordsB := nameWords(a), nameWords(b)
	if len(wordsA) == 0 || len(wordsB) == 0 {
		return 0
	}
	common := 0
	for w := range wordsA {
		if wordsB[w] {
			common++
		} else if isNumber(w) {
			return 0
		}
	}
	for w := range wordsB {
		if !wordsA[w] && isNumber(w) {
			return 0
		}
	}
	return 0.98 * float64(2*common) / float64(len(wordsA)+len(wordsB))
}

func isNumber(word string) bool { return strings.Trim(word, "0123456789") == "" }

func nameWords(name string) map[string]bool {
	words := map[string]bool{}
	for _, w := range strings.Fields(versionTag.ReplaceAllString(name, " ")) {
		if key := nameKey(w); key != "" && key != "the" && key != "a" && key != "vs" {
			words[key] = true
		}
	}
	return words
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func optional[T comparable](value T) *T {
	var zero T
	if value == zero {
		return nil
	}
	return &value
}
