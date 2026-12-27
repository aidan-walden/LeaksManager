package catalog

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"leaks-manager/internal/audio"
	"leaks-manager/internal/audiofile"
	"leaks-manager/internal/library"
	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

const (
	// upgradePrefix starts the names of the downloaded files that wait for the user.
	upgradePrefix = "upgrade-"
	// maxFilesPerSong is how many files to download for a song before giving up on it.
	maxFilesPerSong = 3
	// askAbove is how many downloads the user has to agree to first.
	askAbove = 10
	// freshFor is how long a stored tab is used without asking Google again.
	freshFor = 10 * time.Minute
	// maxHostFailures in a row are a problem of the host, and a check leaves it alone then.
	maxHostFailures = 5
	// maxLinkFailures is after how many checks a link that only gives errors counts as dead.
	maxLinkFailures = 3
	// retryAfter is how long a link that is dead or has a broken file is left alone.
	retryAfter     = 7 * 24 * time.Hour
	defaultPause   = time.Second // between downloads, to go easy on the hosts
	maxCompareTime = 3 * time.Minute
)

// upgrades runs the check for better versions of the user's songs. Its results are in
// song_upgrades, so a check that was stopped goes on where it was.
type upgrades struct {
	mu     sync.Mutex
	status models.UpgradeCheck
	cancel context.CancelFunc // nil unless a check runs
	agree  chan struct{}      // while it waits for the user
	closed bool
	wg     sync.WaitGroup
	report func(models.UpgradeCheck)
	pause  time.Duration // Tests change it.

	// work guards the files and rows of the upgrades while one is judged, taken or dismissed.
	work sync.Mutex
}

func (u *upgrades) update(change func(*models.UpgradeCheck)) {
	u.mu.Lock()
	change(&u.status)
	u.status.Revision++
	status := u.status
	closed := u.closed
	u.mu.Unlock()
	if u.report != nil && !closed {
		u.report(status)
	}
}

func (u *upgrades) changed() { u.update(func(s *models.UpgradeCheck) { s.Changes++ }) }

func (s song) claims() library.Claims {
	return library.Claims{Quality: s.Quality, Availability: s.Availability, Length: s.Length}
}

// CheckUpgrades starts to look for better versions of all songs in the sheets that were
// opened before. It does nothing if a check is running.
func (c *Catalog) CheckUpgrades() error {
	if err := c.startCheck(nil); !errors.Is(err, errChecking) {
		return err
	}
	return nil
}

var errChecking = errors.New("another check for upgrades is still running")

// CheckChosen is CheckUpgrades for the songs that the user chose. It goes by the stored sheets,
// which the user chose from, and leaves everything about the other songs as it is.
func (c *Catalog) CheckChosen(selection models.UpgradeSelection) error {
	if len(selection.SongIDs) == 0 { // Without IDs, the library returns all songs.
		return errors.New("choose at least one song to compare")
	}
	return c.startCheck(&selection)
}

// startCheck starts a check of the chosen songs, or of all if that is nil.
func (c *Catalog) startCheck(chosen *models.UpgradeSelection) error {
	u := &c.upgrades
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return errors.New("the app is closing")
	}
	if u.cancel != nil {
		u.mu.Unlock()
		return errChecking
	}
	ctx, cancel := context.WithCancel(context.Background())
	u.cancel = cancel
	u.agree = make(chan struct{}, 1)
	u.mu.Unlock()
	u.update(func(s *models.UpgradeCheck) {
		*s = models.UpgradeCheck{State: models.UpgradeCheckSearch, Problems: []string{}, Changes: s.Changes, Revision: s.Revision}
		if chosen != nil {
			s.Chosen = len(chosen.SongIDs)
		}
	})
	u.wg.Go(func() {
		err := c.checkUpgrades(ctx, chosen)
		canceled := ctx.Err() != nil
		cancel()
		u.mu.Lock()
		u.cancel = nil
		u.mu.Unlock()
		u.update(func(s *models.UpgradeCheck) {
			s.State, s.Title, s.Finished = models.UpgradeCheckIdle, "", err == nil
			if err != nil && !canceled {
				slog.Warn("check for upgrades", "err", err)
				s.Problems = append(slices.Clone(s.Problems), describeFailure(err))
			}
		})
	})
	return nil
}

// ContinueUpgradeCheck lets a check go on that waits for the user.
func (c *Catalog) ContinueUpgradeCheck() {
	c.upgrades.mu.Lock()
	defer c.upgrades.mu.Unlock()
	if c.upgrades.status.State == models.UpgradeCheckWaiting {
		select {
		case c.upgrades.agree <- struct{}{}:
		default:
		}
	}
}

// CancelUpgradeCheck stops the check. What it found stays.
func (c *Catalog) CancelUpgradeCheck() {
	c.upgrades.mu.Lock()
	defer c.upgrades.mu.Unlock()
	if c.upgrades.cancel != nil {
		c.upgrades.cancel()
	}
}

func (c *Catalog) stopUpgrades() {
	c.upgrades.mu.Lock()
	c.upgrades.closed = true
	c.upgrades.mu.Unlock()
	c.CancelUpgradeCheck()
	done := make(chan struct{})
	go func() { c.upgrades.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		slog.Warn("the check for upgrades did not stop in time")
	}
}

// songPlan is what to look at for a song.
type songPlan struct {
	song       library.UpgradeSong
	yours      audioFile
	candidates []candidate
}

func (p songPlan) downloads() int {
	n := 0
	for _, c := range p.candidates {
		if isDownloadable(c.url) {
			n++
		}
	}
	return min(n, maxFilesPerSong)
}

func (c *Catalog) checkUpgrades(ctx context.Context, chosen *models.UpgradeSelection) error {
	agreed := askAbove
	if chosen == nil {
		if err := c.refreshForUpgrades(ctx); err != nil {
			return err
		}
	} else {
		agreed = max(agreed, chosen.Files)
	}
	plans, err := c.planUpgrades(ctx, chosen)
	if err != nil {
		return err
	}
	files := 0
	for _, plan := range plans {
		files += plan.downloads()
	}
	if files > agreed {
		c.upgrades.update(func(s *models.UpgradeCheck) {
			s.State, s.Done, s.Total, s.Files, s.Title = models.UpgradeCheckWaiting, 0, len(plans), files, ""
		})
		select {
		case <-c.upgrades.agree:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	c.upgrades.update(func(s *models.UpgradeCheck) {
		s.State, s.Done, s.Total, s.Files = models.UpgradeCheckDownload, 0, len(plans), files
	})
	hosts := hostHealth{failures: map[string]int{}}
	for i, plan := range plans {
		c.upgrades.update(func(s *models.UpgradeCheck) { s.Done, s.Title = i, plan.song.Title })
		if err := c.checkSong(ctx, plan, &hosts); err != nil {
			return err
		}
	}
	c.upgrades.update(func(s *models.UpgradeCheck) { s.Done = len(plans) })
	if chosen == nil {
		c.CleanUpgrades(ctx) // of songs that the user deleted meanwhile
	}
	return hosts.problem()
}

// hostHealth keeps a check from asking a host again and again that doesn't work, while it goes
// on with the others.
type hostHealth struct {
	failures map[string]int // in a row
	down     []string
	why      []string
}

func (h *hostHealth) isDown(host string) bool { return slices.Contains(h.down, host) }

func (h *hostHealth) note(host string, err error) {
	switch h.failures[host]++; {
	case errors.Is(err, errLimited):
		h.down, h.why = append(h.down, host), append(h.why, host+" is limiting downloads right now")
	case !isPassing(err):
		h.failures[host] = 0
	case h.failures[host] >= maxHostFailures:
		h.down, h.why = append(h.down, host), append(h.why, host+" can't be reached or has a problem")
	}
}

// problem says which files weren't checked, and why.
func (h *hostHealth) problem() error {
	if len(h.why) == 0 {
		return nil
	}
	// The user reads this one as it is.
	return fmt.Errorf("Not all files were checked: %s. Try again later.", strings.Join(h.why, ", and "))
}

func hostOf(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(u.Hostname(), "www.")
}

// refreshForUpgrades gets the latest version of the tabs with songs. One that can't be
// fetched keeps its stored copy, which is good enough to go on with.
func (c *Catalog) refreshForUpgrades(ctx context.Context) error {
	sources, err := c.sources(ctx)
	if err != nil {
		return err
	}
	for _, s := range sources {
		tabs, err := c.tabs(ctx, s.id)
		if err != nil {
			return err
		}
		for _, t := range tabs {
			if t.HasSongs == nil || !*t.HasSongs || t.FetchedAt != nil && time.Since(time.Unix(*t.FetchedAt, 0)) < freshFor {
				continue
			}
			c.upgrades.update(func(status *models.UpgradeCheck) { status.Title = s.title })
			err := c.refresh(ctx, s, t.GID, false)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				slog.WarnContext(ctx, "refresh a sheet for the upgrades", "sheet", s.id, "tab", t.GID, "err", err)
				c.upgrades.update(func(status *models.UpgradeCheck) {
					status.Problems = append(slices.Clone(status.Problems),
						fmt.Sprintf("“%s” in %s couldn't be updated, so its last copy was used.", t.Name, s.title))
				})
			}
		}
	}
	return nil
}

func (c *Catalog) entries(ctx context.Context) (entryIndex, error) {
	var all []entry
	sources, err := c.sources(ctx)
	if err != nil {
		return entryIndex{}, err
	}
	for _, s := range sources {
		tabs, err := c.tabs(ctx, s.id)
		if err != nil {
			return entryIndex{}, err
		}
		for _, info := range tabs {
			t, err := c.loadTab(ctx, s.id, info.GID)
			if err != nil {
				return entryIndex{}, err
			}
			if t == nil {
				continue
			}
			for _, song := range t.Songs {
				all = append(all, newEntry(song, s))
			}
		}
	}
	return indexEntries(all), nil
}

// planSong finds a song's files that are worth a download. all has the ones too that an
// earlier check settled. Both are empty if the sheets have nothing for the song.
func (c *Catalog) planSong(index entryIndex, s library.UpgradeSong, known map[upgradeKey]knownResult) (plan songPlan, all []candidate, err error) {
	plan.song = s
	matches := index.find(s)
	if len(matches) == 0 {
		return plan, nil, nil
	}
	if plan.yours, err = c.inspect(s.Path); err != nil {
		return plan, nil, err
	}
	all = candidates(s, plan.yours.info, matches)
	for _, candidate := range all {
		result := known[upgradeKey{s.ID, candidate.url}]
		if !result.holds(s, candidate) {
			candidate.failedAt = result.failedAt
			plan.candidates = append(plan.candidates, candidate)
		}
	}
	slices.SortStableFunc(plan.candidates, longestUntried)
	return plan, all, nil
}

// planUpgrades finds the files worth a download, without downloading anything.
func (c *Catalog) planUpgrades(ctx context.Context, chosen *models.UpgradeSelection) ([]songPlan, error) {
	var songIDs []int64 // all
	if chosen != nil {
		songIDs = chosen.SongIDs
	}
	index, err := c.entries(ctx)
	if err != nil {
		return nil, err
	}
	songs, err := c.lib.UpgradeSongs(ctx, songIDs...)
	if err != nil {
		return nil, err
	}
	if err := c.reviewOffers(ctx, index, songs); err != nil {
		return nil, err
	}
	known, err := c.knownUpgrades(ctx, chosen != nil)
	if err != nil {
		return nil, err
	}
	var plans, failedBefore []songPlan
	for i, s := range songs {
		if i%20 == 0 {
			c.upgrades.update(func(status *models.UpgradeCheck) { status.Done, status.Total, status.Title = i, len(songs), s.Title })
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		plan, _, err := c.planSong(index, s, known)
		if err != nil {
			slog.WarnContext(ctx, "read a song for the upgrades", "song", s.ID, "err", err)
			continue
		}
		switch {
		case len(plan.candidates) == 0:
		case plan.candidates[0].failedAt > 0: // They must not keep the check from the other songs.
			failedBefore = append(failedBefore, plan)
		default:
			plans = append(plans, plan)
		}
	}
	slices.SortStableFunc(failedBefore, func(a, b songPlan) int { return longestUntried(a.candidates[0], b.candidates[0]) })
	return append(plans, failedBefore...), nil
}

// longestUntried puts what failed last, and what failed lately after all others. So every link
// gets its turn, even if some never work.
func longestUntried(a, b candidate) int { return cmp.Compare(a.failedAt, b.failedAt) }

// inspect reads how a stored file is encoded.
func (c *Catalog) inspect(storedPath string) (file audioFile, err error) {
	if file.path, err = storage.UploadsFilePath(c.staticPath, storedPath); err != nil {
		return file, err
	}
	stat, err := os.Stat(file.path)
	if err != nil {
		return file, err
	}
	properties, ok := c.inspected.get(file.path, stat)
	if !ok {
		if properties, err = metadata.ReadProperties(file.path); err == nil {
			c.inspected.put(file.path, stat, properties)
		}
	}
	file.info, file.secs = infoOf(properties), properties.Seconds
	return file, err
}

// inspections remembers what inspect read, because the list of songs to choose from needs
// that for a large part of the library, again after every change.
type inspections struct {
	mu     sync.Mutex
	byPath map[string]inspection
}

type inspection struct {
	size       int64
	modified   time.Time
	properties metadata.Properties
}

func (i *inspections) get(path string, stat os.FileInfo) (metadata.Properties, bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	known, ok := i.byPath[path]
	return known.properties, ok && known.size == stat.Size() && known.modified.Equal(stat.ModTime())
}

func (i *inspections) put(path string, stat os.FileInfo, properties metadata.Properties) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.byPath == nil {
		i.byPath = map[string]inspection{}
	}
	i.byPath[path] = inspection{stat.Size(), stat.ModTime(), properties}
}

func (f *audioFile) load(ctx context.Context) error {
	if f.track != nil || f.err != nil {
		return nil
	}
	loadCtx, cancel := context.WithTimeout(ctx, maxCompareTime)
	defer cancel()
	if f.track, f.err = audio.Load(loadCtx, f.path); f.err == nil {
		f.info.Cutoff = f.track.Cutoff()
	}
	return ctx.Err()
}

// checkSong downloads a song's candidates until one is certainly better.
func (c *Catalog) checkSong(ctx context.Context, plan songPlan, hosts *hostHealth) error {
	downloaded := 0
	var browser, rest []candidate
	best, err := c.earlierOffer(ctx, plan) // An earlier offer can still be the best one.
	if err != nil {
		return err
	}
	confirmed := false
	consider := func(upgrade *models.Upgrade) {
		if upgrade != nil && (best == nil || better(*upgrade, *best)) {
			best = upgrade
		}
	}
	for _, candidate := range plan.candidates {
		if !isDownloadable(candidate.url) {
			browser = append(browser, candidate)
			continue
		}
		host := hostOf(candidate.url)
		if down := hosts.isDown(host); down || downloaded >= maxFilesPerSong || confirmed {
			// An offer needs no download to be judged again.
			kept, hasOffer, err := c.judgeAgain(ctx, &plan, candidate)
			if err != nil {
				return ignoreChanged(err)
			}
			consider(kept)
			if !hasOffer && !down {
				rest = append(rest, candidate)
			}
			continue
		}
		if downloaded++; downloaded > 1 || hosts.failures[host] > 0 {
			select {
			case <-time.After(cmp.Or(c.upgrades.pause, defaultPause)):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		upgrade, err := c.checkCandidate(ctx, &plan, candidate)
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case storage.IsFull(err):
			return err
		case errors.Is(err, library.ErrSongChanged): // The next check looks at the song again.
			return nil
		case err != nil:
			slog.WarnContext(ctx, "check an upgrade", "song", plan.song.ID, "url", candidate.url, "err", err)
			kept, hasOffer, judgeErr := c.judgeAgain(ctx, &plan, candidate)
			if judgeErr != nil {
				return ignoreChanged(judgeErr)
			}
			consider(kept)
			if errors.Is(err, errNeedsBrowser) {
				if !hasOffer {
					browser = append(browser, candidate)
				}
				continue
			}
			c.upgrades.update(func(s *models.UpgradeCheck) { s.Failed++ })
			if !hasOffer {
				if err := c.checkFailed(ctx, plan.song, candidate, err); err != nil {
					return ignoreChanged(err)
				}
			}
			hosts.note(host, err)
			continue
		}
		hosts.failures[host] = 0
		confirmed = confirmed || upgrade != nil && upgrade.Certainty == models.UpgradeConfirmed
		consider(upgrade)
	}
	// A page for the user to open only helps if nothing else was found.
	if best == nil && len(browser) > 0 {
		candidate := browser[0]
		browser = browser[1:]
		upgrade := c.newUpgrade(plan, candidate)
		upgrade.Certainty, upgrade.Reasons, upgrade.CanTag = models.UpgradeInBrowser, candidate.claimedReasons(), true
		upgrade.Theirs.Seconds = float64(seconds(candidate.entry.song.Length))
		if !candidate.certain {
			upgrade.Notes = append(upgrade.Notes, "The sheet doesn't make clear that this is the same song")
		}
		best = &upgrade
		if err := c.saveUpgrade(ctx, plan.song, candidate, "offer", best); err != nil {
			return ignoreChanged(err)
		}
	}
	if best == nil {
		return nil
	}
	for _, candidate := range append(browser, rest...) { // Or the next check would offer them on top.
		if err := c.saveUpgrade(ctx, plan.song, candidate, "skipped", nil); err != nil {
			return ignoreChanged(err)
		}
	}
	return c.keepOnly(ctx, plan.song.ID, best.URL)
}

// isPassing reports whether a failure says nothing about the file.
func isPassing(err error) bool {
	_, isStatus := errors.AsType[statusError](err)
	return isStatus || isNetworkError(err) || errors.Is(err, errLimited)
}

// checkFailed notes that a file couldn't be checked, so that the next check tries it again, or
// leaves it alone for some days.
func (c *Catalog) checkFailed(ctx context.Context, s library.UpgradeSong, candidate candidate, reason error) error {
	err := c.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT data ->> '$.Failures' FROM song_upgrades WHERE song_id = ? AND url = ?), 0)`,
		s.ID, candidate.url).Scan(&candidate.failures)
	if err != nil {
		return err
	}
	if _, isStatus := errors.AsType[statusError](reason); isStatus {
		candidate.failures++
	}
	state := "dead"
	if isPassing(reason) && candidate.failures < maxLinkFailures {
		state = "failed"
	}
	return c.saveUpgrade(ctx, s, candidate, state, nil)
}

// judgeAgain is for a file that can't or needn't be downloaded. An earlier offer of it still has
// its copy, so that one is judged by what the sheet says now.
func (c *Catalog) judgeAgain(ctx context.Context, plan *songPlan, candidate candidate) (upgrade *models.Upgrade, hasOffer bool, err error) {
	offers, err := c.storedOffers(ctx, `u.song_id = ? AND u.url = ?`, plan.song.ID, candidate.url)
	if err != nil || len(offers) == 0 || offers[0].Theirs.Path == nil {
		return nil, false, err
	}
	kept, err := c.copyOffer(offers[0])
	if err == nil {
		if upgrade, _, err = c.examine(ctx, plan, candidate, kept); err == nil {
			return upgrade, true, nil
		}
	}
	if ctx.Err() != nil || errors.Is(err, library.ErrSongChanged) || storage.IsFull(err) {
		return nil, true, err
	}
	slog.WarnContext(ctx, "judge an upgrade again", "song", plan.song.ID, "err", err)
	return &offers[0].Upgrade, true, nil
}

// copyOffer returns a temporary copy of an offer's file, for examine.
func (c *Catalog) copyOffer(o offer) (tempPath string, err error) {
	fullPath, err := storage.UploadsFilePath(c.staticPath, *o.Theirs.Path)
	if err != nil {
		return "", err
	}
	from, err := os.Open(fullPath)
	if err != nil {
		return "", err
	}
	defer from.Close()
	to, err := os.CreateTemp(c.dir(), partialPrefix+"*")
	if err != nil {
		return "", err
	}
	_, err = io.Copy(to, from)
	if err := errors.Join(err, to.Close()); err != nil {
		os.Remove(to.Name())
		return "", err
	}
	return to.Name(), nil
}

// ignoreChanged is for a song that was changed or deleted during its check.
func ignoreChanged(err error) error {
	if errors.Is(err, library.ErrSongChanged) {
		return nil
	}
	return err
}

// earlierOffer returns the song's offer from an earlier check, unless this one looks at the
// same file again.
func (c *Catalog) earlierOffer(ctx context.Context, plan songPlan) (*models.Upgrade, error) {
	offers, err := c.storedOffers(ctx, `u.song_id = ?`, plan.song.ID)
	for _, o := range offers {
		if !slices.ContainsFunc(plan.candidates, func(c candidate) bool { return c.url == o.URL }) {
			return &o.Upgrade, err
		}
	}
	return nil, err
}

var certaintyRank = map[models.UpgradeCertainty]int{models.UpgradeConfirmed: 4, models.UpgradeUncertain: 3, models.UpgradeTradeOff: 2, models.UpgradeUnchecked: 1}

func better(a, b models.Upgrade) bool {
	return cmp.Or(cmp.Compare(certaintyRank[a.Certainty], certaintyRank[b.Certainty]), -compareBool(a.CanTag, b.CanTag),
		cmp.Compare(len(b.Drawbacks), len(a.Drawbacks)), cmp.Compare(a.Theirs.Kbps, b.Theirs.Kbps)) > 0
}

// checkCandidate downloads and judges a file. It returns nil if it is no upgrade.
func (c *Catalog) checkCandidate(ctx context.Context, plan *songPlan, candidate candidate) (*models.Upgrade, error) {
	c.upgrades.update(func(s *models.UpgradeCheck) { s.State = models.UpgradeCheckDownload })
	file, err := os.CreateTemp(c.dir(), partialPrefix+"*")
	if err != nil {
		return nil, err
	}
	_, err = c.download(ctx, candidate.url, file, func(int64, int64) {})
	if err := errors.Join(err, file.Close()); err != nil {
		os.Remove(file.Name())
		return nil, err
	}
	upgrade, _, err := c.examine(ctx, plan, candidate, file.Name())
	return upgrade, err
}

// examine judges a file at a temporary path, and keeps it if it is an upgrade. Otherwise it
// deletes the file and says why.
func (c *Catalog) examine(ctx context.Context, plan *songPlan, candidate candidate, tempPath string) (upgrade *models.Upgrade, rejection string, err error) {
	defer func() { os.Remove(tempPath) }() // fails harmlessly once the file is moved
	_, named, err := audiofile.Check(tempPath)
	tempPath = named
	if errors.Is(err, audiofile.ErrWebPage) {
		return nil, "", errNeedsBrowser
	}
	if err != nil {
		return nil, "", err
	}
	properties, err := metadata.ReadProperties(tempPath)
	if err != nil {
		return nil, "", err
	}
	theirs := audioFile{path: tempPath, info: infoOf(properties), secs: properties.Seconds}
	if err := errors.Join(plan.yours.load(ctx), theirs.load(ctx)); err != nil {
		return nil, "", err
	}
	var compared audio.Comparison
	if plan.yours.track != nil && theirs.track != nil {
		compareCtx, cancel := context.WithTimeout(ctx, maxCompareTime)
		compared, err = audio.Compare(compareCtx, plan.yours.track, theirs.track)
		cancel()
		if err != nil {
			return nil, "", err
		}
	}
	v := judge(candidate, &plan.yours, &theirs, compared)
	if v.certainty == "" {
		return nil, v.rejection, c.saveUpgrade(ctx, plan.song, candidate, "rejected", nil)
	}
	storedPath := path.Join(storage.UploadsRoot, string(storage.Catalog), upgradePrefix+strings.TrimPrefix(filepath.Base(tempPath), partialPrefix))
	fullPath, err := storage.UploadsFilePath(c.staticPath, storedPath)
	if err != nil {
		return nil, "", err
	}
	// Until its row is there, the file would look like one that nobody needs.
	c.upgrades.work.Lock()
	defer c.upgrades.work.Unlock()
	if err := errors.Join(os.Chmod(tempPath, 0o644), os.Rename(tempPath, fullPath)); err != nil {
		return nil, "", err
	}
	result := c.newUpgrade(*plan, candidate)
	result.Certainty, result.Offset, result.CanTag, result.Decision = v.certainty, v.offset, theirs.canTag(), v.decision
	result.Reasons, result.Drawbacks, result.Notes = nonNil(v.reasons), nonNil(v.drawbacks), nonNil(v.notes)
	result.Theirs = theirs.describe(storedPath)
	if err := c.saveUpgradeLocked(ctx, plan.song, candidate, "offer", &result); err != nil {
		os.Remove(fullPath)
		return nil, "", err
	}
	return &result, "", nil
}

func (c *Catalog) newUpgrade(plan songPlan, candidate candidate) models.Upgrade {
	return models.Upgrade{SongID: plan.song.ID, Reasons: []string{}, Drawbacks: []string{}, Notes: []string{},
		Yours: plan.yours.describe(plan.song.Path), SheetTitle: candidate.entry.song.Title, SheetName: candidate.entry.source.title,
		URL: candidate.url, Host: hostOf(candidate.url)}
}

// --- Stored results ---

type upgradeKey struct {
	songID int64
	url    string
}

// fingerprint changes when a result doesn't hold any more.
func fingerprint(songPath string, c candidate) string {
	s := c.entry.song
	return hashKey(songPath, s.Quality, s.Availability, s.Length, fmt.Sprint(c.certain, c.unnamed, c.untagged))
}

// knownResult is what an earlier check found out about a file.
type knownResult struct {
	state       string // of the row, or "" without one
	fingerprint string
	failedAt    int64 // when it couldn't be checked, in milliseconds, or 0
	left        bool  // It isn't worth another try yet.
	hasOffer    bool  // The song has one, so that it needs no other.
}

// holds reports whether there is nothing to find out again.
func (k knownResult) holds(s library.UpgradeSong, candidate candidate) bool {
	switch {
	case k.left:
		return true
	case k.failedAt > 0, k.state == "skipped" && !k.hasOffer:
		return false
	}
	return k.fingerprint == fingerprint(s.Path, candidate)
}

// knownUpgrades returns the stored results. If the user chooses the songs, a dead link is worth
// another try at once: it may work again, and nobody else decides to ask for it.
func (c *Catalog) knownUpgrades(ctx context.Context, choosing bool) (map[upgradeKey]knownResult, error) {
	rows, err := c.db.QueryContext(ctx, `SELECT song_id, url, state, fingerprint, iif(state IN ('failed', 'dead'), checked_at, 0), state = 'dead' AND checked_at > ? AND NOT ?,
		EXISTS (SELECT 1 FROM song_upgrades o JOIN songs s ON s.id = o.song_id WHERE o.song_id = u.song_id AND o.state = 'offer' AND o.dismissed = 0
			AND o.data ->> '$.yours.path' = s.filepath)
		FROM song_upgrades u`, time.Now().Add(-retryAfter).UnixMilli(), choosing)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	known := map[upgradeKey]knownResult{}
	for rows.Next() {
		var key upgradeKey
		var result knownResult
		if err := rows.Scan(&key.songID, &key.url, &result.state, &result.fingerprint, &result.failedAt, &result.left, &result.hasOffer); err != nil {
			return nil, err
		}
		known[key] = result
	}
	return known, rows.Err()
}

// storedUpgrade is what the data column has. The origin is for the song once it has the file.
type storedUpgrade struct {
	models.Upgrade
	Origin library.CatalogOrigin
	// SongName is the name that the song had. Under another one it can be another version.
	SongName string
	// Unlisted means that the sheet no longer has the file.
	Unlisted bool
	// Failures is how many checks in a row got an error from the host for this link.
	Failures int
}

// nameOf returns what tells a song of the library apart from others.
func nameOf(s library.UpgradeSong) string {
	id, _ := identify(s.Title)
	artists := make([]string, len(s.Artists))
	for i, artist := range s.Artists {
		artists[i] = nameKey(artist)
	}
	slices.Sort(artists)
	return hashKey(append([]string{id.title, id.version}, artists...)...)
}

// saveUpgrade stores a result. A file from an earlier one for the same link is deleted.
func (c *Catalog) saveUpgrade(ctx context.Context, s library.UpgradeSong, candidate candidate, state string, upgrade *models.Upgrade) error {
	c.upgrades.work.Lock()
	defer c.upgrades.work.Unlock()
	return c.saveUpgradeLocked(ctx, s, candidate, state, upgrade)
}

// saveUpgradeLocked is saveUpgrade for a caller that holds work.
func (c *Catalog) saveUpgradeLocked(ctx context.Context, s library.UpgradeSong, candidate candidate, state string, upgrade *models.Upgrade) error {
	stored := storedUpgrade{Origin: library.CatalogOrigin{SpreadsheetID: candidate.entry.source.spreadsheetID,
		SongKey: candidate.entry.song.Key, URL: candidate.url, Claims: candidate.entry.song.claims()}, SongName: nameOf(s), Failures: candidate.failures}
	var file *string
	if upgrade != nil {
		stored.Upgrade, file = *upgrade, upgrade.Theirs.Path
	}
	data, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	var old *string
	if err := c.db.QueryRowContext(ctx, `SELECT (SELECT file FROM song_upgrades WHERE song_id = ? AND url = ?)`, s.ID, candidate.url).Scan(&old); err != nil {
		return err
	}
	result, err := c.db.ExecContext(ctx, `INSERT INTO song_upgrades (song_id, url, fingerprint, state, file, data, checked_at)
		SELECT id, ?2, ?3, ?4, ?5, ?6, ?8 FROM songs WHERE id = ?1 AND filepath = ?7
		ON CONFLICT (song_id, url) DO UPDATE SET fingerprint = ?3, state = ?4, file = ?5, data = ?6, checked_at = ?8, dismissed = 0`,
		s.ID, candidate.url, fingerprint(s.Path, candidate), state, file, string(data), s.Path, time.Now().UnixMilli())
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return cmp.Or(err, library.ErrSongChanged)
	}
	if old != nil && (file == nil || *old != *file) {
		storage.CleanupFiles(c.staticPath, []string{*old})
	}
	if state == "offer" {
		c.upgrades.changed()
	}
	return nil
}

// keepOnly takes back the other offers for a song, so that the user sees one.
func (c *Catalog) keepOnly(ctx context.Context, songID int64, keepURL string) error {
	c.upgrades.work.Lock()
	defer c.upgrades.work.Unlock()
	defer c.upgrades.changed()
	return c.retire(ctx, `song_id = ? AND url != ? AND state = 'offer'`, `state = 'skipped'`, songID, keepURL)
}

// retire changes rows that need no file any more, and deletes their files. The caller holds work.
func (c *Catalog) retire(ctx context.Context, where, set string, args ...any) error {
	rows, err := c.db.QueryContext(ctx, `SELECT file FROM song_upgrades WHERE file IS NOT NULL AND `+where, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var files []string
	for rows.Next() {
		var file string
		if err := rows.Scan(&file); err != nil {
			return err
		}
		files = append(files, file)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if _, err := c.db.ExecContext(ctx, `UPDATE song_upgrades SET file = NULL, `+set+` WHERE `+where, args...); err != nil {
		return err
	}
	storage.CleanupFiles(c.staticPath, files)
	return nil
}

// CleanUpgrades deletes the files that no offer is about, and takes back the offers whose
// file is gone.
func (c *Catalog) CleanUpgrades(ctx context.Context) {
	c.upgrades.work.Lock()
	defer c.upgrades.work.Unlock()
	offers, err := c.storedOffers(ctx, `1`)
	if err != nil {
		slog.Warn("read the upgrades", "err", err)
		return
	}
	used := map[string]bool{}
	for _, offer := range offers {
		if offer.Theirs.Path != nil {
			used[path.Base(*offer.Theirs.Path)] = true
		}
	}
	files, _ := filepath.Glob(filepath.Join(c.dir(), upgradePrefix+"*"))
	for _, file := range files {
		if !used[filepath.Base(file)] {
			os.Remove(file)
		}
	}
	for _, offer := range offers {
		if offer.Theirs.Path == nil {
			continue
		}
		if fullPath, err := storage.UploadsFilePath(c.staticPath, *offer.Theirs.Path); err == nil {
			if _, err := os.Stat(fullPath); err != nil { // The next check gets it again.
				if _, err := c.db.ExecContext(ctx, `DELETE FROM song_upgrades WHERE id = ?`, offer.ID); err != nil {
					slog.Warn("forget an upgrade", "err", err)
				}
			}
		}
	}
}

type offer struct {
	storedUpgrade
	songPath    string // that it was compared with
	fingerprint string
	asked       *string
}

const (
	noteUnlisted = "The sheet no longer lists this file"
	noteRenamed  = "You renamed the song after the check, so this can be another version"
)

// doubt makes an offer one that the user has to look at.
func doubt(u *models.Upgrade, note string) {
	if !slices.Contains(u.Notes, note) {
		u.Notes = append(slices.Clone(u.Notes), note)
	}
	if u.Certainty == models.UpgradeConfirmed {
		u.Certainty = models.UpgradeUncertain
	}
}

// reviewOffers takes back what no longer fits the sheets or the names of the songs.
func (c *Catalog) reviewOffers(ctx context.Context, index entryIndex, songs []library.UpgradeSong) error {
	c.upgrades.work.Lock()
	defer c.upgrades.work.Unlock()
	offers, err := c.storedOffers(ctx, `1`)
	if err != nil || len(offers) == 0 {
		return err
	}
	byID := make(map[int64]library.UpgradeSong, len(songs))
	for _, s := range songs {
		byID[s.ID] = s
	}
	listed := map[string]bool{}
	for _, e := range index.all {
		for _, link := range e.song.Links {
			listed[linkID(link)] = true
		}
	}
	changed := false
	for _, o := range offers {
		s, ok := byID[o.SongID]
		if !ok {
			continue
		}
		yours, err := c.inspect(s.Path)
		if err != nil {
			continue // The check skips the song too.
		}
		all := candidates(s, yours.info, index.find(s))
		i := slices.IndexFunc(all, func(c candidate) bool { return linkID(c.url) == linkID(o.URL) })
		name, unlisted := o.SongName, i < 0
		// Under its new name the song still fits, and nothing else changed. Otherwise the check
		// looks at it again.
		if i >= 0 && o.fingerprint == fingerprint(s.Path, all[i]) {
			name = nameOf(s)
		}
		switch {
		case unlisted && (listed[linkID(o.URL)] || o.Theirs.Path == nil): // It is another song or a worse file now.
			err = c.retire(ctx, `id = ?`, `state = 'skipped'`, o.ID)
		case unlisted != o.Unlisted || name != o.SongName:
			_, err = c.db.ExecContext(ctx, `UPDATE song_upgrades SET data = json_set(data, '$.Unlisted', json(?), '$.SongName', ?) WHERE id = ?`,
				fmt.Sprint(unlisted), name, o.ID)
		default:
			continue
		}
		if err != nil {
			return err
		}
		changed = true
	}
	if changed {
		c.upgrades.changed()
	}
	return nil
}

// reviewAfterRefresh is for a sheet that changed outside of a check.
func (c *Catalog) reviewAfterRefresh(ctx context.Context) {
	offers, err := c.storedOffers(ctx, `1`)
	if err == nil && len(offers) > 0 {
		var index entryIndex
		var songs []library.UpgradeSong
		if index, err = c.entries(ctx); err == nil {
			if songs, err = c.lib.UpgradeSongs(ctx); err == nil {
				err = c.reviewOffers(ctx, index, songs)
			}
		}
	}
	if err != nil {
		slog.WarnContext(ctx, "review the upgrades", "err", err)
	}
}

// storedOffers returns the offers that still hold: for songs that have the same file.
func (c *Catalog) storedOffers(ctx context.Context, where string, args ...any) ([]offer, error) {
	rows, err := c.db.QueryContext(ctx, `SELECT u.id, u.data, s.filepath, u.fingerprint, u.asked FROM song_upgrades u JOIN songs s ON s.id = u.song_id
		WHERE u.state = 'offer' AND u.dismissed = 0 AND u.data ->> '$.yours.path' = s.filepath AND `+where+` ORDER BY u.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var offers []offer
	for rows.Next() {
		var o offer
		var id int64
		var data string
		if err := rows.Scan(&id, &data, &o.songPath, &o.fingerprint, &o.asked); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(data), &o.storedUpgrade); err != nil {
			return nil, err
		}
		o.ID = id
		knowConversion(&o.Upgrade)
		if o.Unlisted {
			doubt(&o.Upgrade, noteUnlisted)
		}
		offers = append(offers, o)
	}
	return offers, rows.Err()
}

// knowConversion updates an offer from before the app converted WAV and AIFF.
func knowConversion(u *models.Upgrade) {
	if u.CanTag || u.Theirs.Path == nil || !audio.CanConvert(u.Theirs.Format, 2) {
		return
	}
	u.CanTag = true
	u.Drawbacks = slices.DeleteFunc(u.Drawbacks, func(text string) bool { return strings.HasSuffix(text, untaggableFormat) })
	if u.Certainty == models.UpgradeTradeOff && len(u.Drawbacks) == 0 {
		u.Certainty = models.UpgradeUncertain
	}
}

func (c *Catalog) offer(ctx context.Context, id int64) (offer, error) {
	offers, err := c.storedOffers(ctx, `u.id = ?`, id)
	if err == nil && len(offers) == 0 {
		err = library.ErrSongChanged
	}
	if err != nil {
		return offer{}, err
	}
	return offers[0], nil
}

// current is the offer as the user sees it. The revision changes with anything that matters
// for taking it.
func (o offer) current(s library.UpgradeSong) models.Upgrade {
	u := o.Upgrade
	if o.SongName != nameOf(s) {
		doubt(&u, noteRenamed)
		u.Decision = nil // What if it isn't the same song?
	}
	u.Revision, u.Asked = "", false
	data, _ := json.Marshal(u) // can't fail: it was JSON before
	u.Revision = hashKey(string(data))
	u.Asked = u.Decision != nil && o.asked != nil && *o.asked == question(u)
	return u
}

// question changes if the user has something else to choose between. Another copy of the same
// file or a new note is no reason to ask again.
func question(u models.Upgrade) string {
	u.Theirs.Path = nil
	data, _ := json.Marshal([]any{u.Yours, u.Theirs, u.Decision})
	return hashKey(string(data))
}

var errOfferChanged = errors.New("this upgrade changed in the meantime: look at it again")

// chosen returns an offer if it is still the one that the user saw.
func (c *Catalog) chosen(ctx context.Context, choice models.UpgradeChoice) (o offer, title string, err error) {
	title = "A song"
	if o, err = c.offer(ctx, choice.ID); err != nil {
		return o, title, err
	}
	title = o.SheetTitle
	songs, err := c.lib.UpgradeSongs(ctx, o.SongID)
	if err != nil {
		return o, title, err
	}
	if len(songs) == 0 {
		return o, title, library.ErrSongChanged
	}
	title = songs[0].Title
	current := o.current(songs[0])
	o.Decision = current.Decision
	if current.Revision != choice.Revision {
		return o, title, errOfferChanged
	}
	return o, title, nil
}

// Upgrades lists the offers, the best first, with what is stored about earlier ones.
func (c *Catalog) Upgrades(ctx context.Context) (models.UpgradeList, error) {
	c.upgrades.mu.Lock()
	list := models.UpgradeList{Upgrades: []models.Upgrade{}, Check: c.upgrades.status}
	c.upgrades.mu.Unlock()
	offers, err := c.storedOffers(ctx, `1`)
	if err != nil {
		return list, err
	}
	songs, err := c.lib.UpgradeSongs(ctx)
	if err != nil {
		return list, err
	}
	byID := make(map[int64]library.UpgradeSong, len(songs))
	for _, s := range songs {
		byID[s.ID] = s
	}
	for _, o := range offers {
		s, ok := byID[o.SongID]
		if !ok {
			continue
		}
		upgrade := o.current(s)
		upgrade.Title, upgrade.Artist, upgrade.ArtworkPath, upgrade.InMusicApp = s.Title, strings.Join(s.Artists, ", "), s.ArtworkPath, s.InMusicApp
		switch {
		case s.InICloud && upgrade.Theirs.Path != nil && !library.UploadableToICloud(*upgrade.Theirs.Path) &&
			!(upgrade.CanTag && audio.CanConvert(upgrade.Theirs.Format, 2)): // ReplaceAudio converts it.
			upgrade.ICloud = models.UpgradeWrongFormat
		case s.InICloud:
			upgrade.ICloud = models.UpgradeReplacesICloud
		case s.MaybeInICloud:
			upgrade.ICloud = models.UpgradeUnknownTrack
		}
		list.Upgrades = append(list.Upgrades, upgrade)
	}
	slices.SortStableFunc(list.Upgrades, func(a, b models.Upgrade) int {
		return cmp.Or(cmp.Compare(certaintyRank[b.Certainty], certaintyRank[a.Certainty]), cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)))
	})
	list.Replaced, err = c.lib.ReplacedFiles(ctx)
	return list, err
}

// TakeUpgrades gives songs their better file. One that fails doesn't hold up the others.
func (c *Catalog) TakeUpgrades(ctx context.Context, choices []models.UpgradeChoice) (models.UpgradeResult, error) {
	result := models.UpgradeResult{Failures: []models.UpgradeFailure{}}
	defer c.upgrades.changed()
	for _, choice := range choices {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		title, err := c.takeUpgrade(ctx, choice, len(choices) == 1)
		if err != nil {
			slog.WarnContext(ctx, "upgrade a song", "upgrade", choice.ID, "err", err)
			result.Failures = append(result.Failures, models.UpgradeFailure{Title: title, Error: err.Error()})
			continue
		}
		result.Applied++
	}
	return result, nil
}

func (c *Catalog) takeUpgrade(ctx context.Context, choice models.UpgradeChoice, alone bool) (title string, err error) {
	c.upgrades.work.Lock()
	defer c.upgrades.work.Unlock()
	o, title, err := c.chosen(ctx, choice)
	if err != nil {
		return title, err
	}
	if o.Decision != nil && !alone {
		return title, errors.New("each file is better in some way: choose one for this song by itself")
	}
	if o.Theirs.Path == nil {
		return title, errors.New("this file has to be downloaded in the browser first")
	}
	fullPath, err := storage.UploadsFilePath(c.staticPath, *o.Theirs.Path)
	if err != nil {
		return title, err
	}
	// Half an upgrade helps nobody, so the user quitting doesn't stop it.
	if err := c.lib.ReplaceAudio(context.WithoutCancel(ctx), o.SongID, o.songPath, fullPath, &o.Origin); err != nil {
		return title, err
	}
	return title, errors.Join(c.retire(context.WithoutCancel(ctx), `id = ?`, `state = 'applied'`, o.ID),
		c.retire(context.WithoutCancel(ctx), `song_id = ? AND state = 'offer'`, `state = 'skipped'`, o.SongID))
}

// DismissUpgrades takes offers off the list for good. A song only gets another one when a
// sheet lists something new.
func (c *Catalog) DismissUpgrades(ctx context.Context, choices []models.UpgradeChoice) error {
	c.upgrades.work.Lock()
	defer c.upgrades.work.Unlock()
	defer c.upgrades.changed()
	for _, choice := range choices {
		o, _, err := c.chosen(ctx, choice)
		if errors.Is(err, library.ErrSongChanged) {
			continue // It is gone already.
		}
		if err != nil {
			return err
		}
		if err := c.retire(ctx, `id = ?`, `dismissed = 1`, o.ID); err != nil {
			return err
		}
	}
	return nil
}

// DecideUpgradesLater notes that the user saw the choice between two files and left it open, so
// that nobody asks again. The offers stay.
func (c *Catalog) DecideUpgradesLater(ctx context.Context, choices []models.UpgradeChoice) error {
	c.upgrades.work.Lock()
	defer c.upgrades.work.Unlock()
	defer c.upgrades.changed()
	for _, choice := range choices {
		o, _, err := c.chosen(ctx, choice)
		if errors.Is(err, library.ErrSongChanged) || errors.Is(err, errOfferChanged) {
			continue // They haven't seen what it is now.
		}
		if err != nil {
			return err
		}
		if _, err := c.db.ExecContext(ctx, `UPDATE song_upgrades SET asked = ? WHERE id = ?`, question(o.Upgrade), o.ID); err != nil {
			return err
		}
	}
	return nil
}

// UndoUpgrade gives a song the file back that it had before. It returns whether iCloud may have
// both versions now, because the new one was already on its way.
func (c *Catalog) UndoUpgrade(ctx context.Context, songID int64) (twoTracks bool, err error) {
	defer c.upgrades.changed()
	if twoTracks, err = c.lib.UndoLeavesTwoTracks(ctx, songID); err != nil {
		return false, err
	}
	return twoTracks, c.lib.UndoReplaceAudio(ctx, songID)
}

// DeleteReplacedFiles deletes the files from before the upgrades.
func (c *Catalog) DeleteReplacedFiles(ctx context.Context) error {
	defer c.upgrades.changed()
	return c.lib.DeleteReplacedFiles(ctx)
}

// UseDownloadedFile compares a file that the user downloaded in the browser with the song,
// like any other. data is base64. It fails if the file is no upgrade.
func (c *Catalog) UseDownloadedFile(ctx context.Context, id int64, data string) error {
	o, err := c.offer(ctx, id)
	if err != nil {
		return err
	}
	index, err := c.entries(ctx)
	if err != nil {
		return err
	}
	songs, err := c.lib.UpgradeSongs(ctx, o.SongID)
	if err != nil {
		return err
	}
	if len(songs) == 0 {
		return library.ErrSongChanged
	}
	plan := songPlan{song: songs[0]}
	if plan.yours, err = c.inspect(songs[0].Path); err != nil {
		return err
	}
	all := candidates(songs[0], plan.yours.info, index.find(songs[0]))
	i := slices.IndexFunc(all, func(c candidate) bool { return c.url == o.URL })
	if i < 0 {
		return errors.New("the sheet no longer lists this file: check for upgrades again")
	}
	file, err := os.CreateTemp(c.dir(), partialPrefix+"*")
	if err != nil {
		return err
	}
	_, err = io.Copy(file, base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)))
	if err := errors.Join(err, file.Close()); err != nil {
		os.Remove(file.Name())
		return err
	}
	upgrade, rejection, err := c.examine(ctx, &plan, all[i], file.Name())
	switch {
	case errors.Is(err, errNeedsBrowser):
		return audiofile.ErrWebPage
	case err != nil || upgrade != nil:
		return err
	}
	// A wrong file must not take the offer away.
	if err := c.saveUpgrade(ctx, plan.song, all[i], "offer", &o.Upgrade); err != nil {
		return err
	}
	return errors.New("This file is no upgrade. " + rejection)
}
