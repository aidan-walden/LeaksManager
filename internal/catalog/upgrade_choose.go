package catalog

import (
	"cmp"
	"context"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"sync"

	"leaks-manager/internal/library"
	"leaks-manager/internal/models"
)

// UpgradeCandidates lists the songs that a check could compare with a file from the stored
// sheets, so that the user can choose some. It neither downloads nor changes anything.
func (c *Catalog) UpgradeCandidates(ctx context.Context) (models.UpgradeCandidates, error) {
	list := models.UpgradeCandidates{Songs: []models.UpgradeCandidate{}}
	if err := c.db.QueryRowContext(ctx, `SELECT MIN(fetched_at) FROM catalog_tabs WHERE has_songs`).Scan(&list.FetchedAt); err != nil {
		return list, err
	}
	index, err := c.entries(ctx)
	if err != nil {
		return list, err
	}
	songs, err := c.lib.UpgradeSongs(ctx)
	if err != nil {
		return list, err
	}
	list.LibrarySongs, list.SheetSongs = len(songs), len(index.all)
	known, err := c.knownUpgrades(ctx, true)
	if err != nil {
		return list, err
	}
	offered := map[int64]bool{}
	for key, result := range known {
		offered[key.songID] = offered[key.songID] || result.hasOffer
	}

	// Reading the files takes the longest by far the first time.
	found := make([]*models.UpgradeCandidate, len(songs))
	var wg sync.WaitGroup
	next := make(chan int)
	for range min(runtime.NumCPU(), 8) {
		wg.Go(func() {
			for i := range next {
				found[i] = c.upgradeCandidate(ctx, index, songs[i], known)
			}
		})
	}
	for i := range songs {
		if ctx.Err() != nil {
			break
		}
		next <- i
	}
	close(next)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return list, err
	}
	for _, song := range found {
		if song != nil {
			song.Offered = offered[song.SongID]
			list.Songs = append(list.Songs, *song)
		}
	}
	slices.SortStableFunc(list.Songs, func(a, b models.UpgradeCandidate) int {
		return cmp.Or(compareBool(a.State != models.UpgradeCandidateDone, b.State != models.UpgradeCandidateDone),
			cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)))
	})
	return list, nil
}

// upgradeCandidate returns nil for a song without a file that may be better.
func (c *Catalog) upgradeCandidate(ctx context.Context, index entryIndex, s library.UpgradeSong, known map[upgradeKey]knownResult) *models.UpgradeCandidate {
	plan, all, err := c.planSong(index, s, known)
	if err != nil {
		slog.WarnContext(ctx, "read a song for the upgrades", "song", s.ID, "err", err)
	}
	if err != nil || len(all) == 0 {
		return nil
	}
	best := all[0]
	if len(plan.candidates) > 0 {
		best = plan.candidates[0]
	}
	sheet := best.entry.song
	return &models.UpgradeCandidate{SongID: s.ID, Title: s.Title, Artist: strings.Join(s.Artists, ", "), Album: s.Album, ArtworkPath: s.ArtworkPath,
		State: candidateState(plan, all, known), Yours: plan.yours.describe(s.Path), SheetTitle: sheet.Title, SheetName: best.entry.source.title,
		Quality: sheet.Quality, Availability: sheet.Availability, Length: sheet.Length, Certain: best.certain || best.unnamed, Files: plan.downloads()}
}

func candidateState(plan songPlan, all []candidate, known map[upgradeKey]knownResult) models.UpgradeCandidateState {
	stateOf := func(candidate candidate) string { return known[upgradeKey{plan.song.ID, candidate.url}].state }
	isNew := func(candidate candidate) bool { return stateOf(candidate) == "" }
	switch open := plan.candidates; {
	case len(open) == 0:
		return models.UpgradeCandidateDone
	case !slices.ContainsFunc(all, func(candidate candidate) bool { return !isNew(candidate) }):
		return models.UpgradeCandidateNew
	case slices.ContainsFunc(open, func(candidate candidate) bool { return candidate.failedAt == 0 }):
		return models.UpgradeCandidateMore
	case slices.ContainsFunc(open, func(candidate candidate) bool { return stateOf(candidate) == "failed" }):
		return models.UpgradeCandidateFailed
	}
	return models.UpgradeCandidateBroken
}
