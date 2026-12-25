package library

import (
	"slices"
	"testing"

	"leaks-manager/internal/models"
)

func TestMatchPatterns(t *testing.T) {
	patterns := []pattern{
		{term: "metro boomin", producerID: 1},
		{term: "metro", producerID: 1, artistIDs: []int64{100}},
		{term: "wheezy", producerID: 2},
		{term: "wheezy outta here", producerID: 2},
		{term: "cash", producerID: 3},
	}
	for _, tc := range []struct {
		name, filename string
		songArtistIDs  []int64
		patterns       []pattern
		want           []int64
	}{
		{name: "exact name", filename: "Song [Metro Boomin].mp3", want: []int64{1}},
		{name: "alias with valid artist", filename: "Song [Metro].mp3", songArtistIDs: []int64{100}, want: []int64{1}},
		{name: "alias with other artist", filename: "Song [Metro].mp3", songArtistIDs: []int64{999}, want: []int64{}},
		{name: "alias with no artists", filename: "Song [Metro].mp3", want: []int64{}},
		{name: "multi-word term in joined word", filename: "metroboomintrack.mp3", want: []int64{}},
		{name: "longer alias wins", filename: "Track (Wheezy Outta Here).mp3", want: []int64{2}},
		{name: "several producers", filename: "Song [Metro] (Wheezy Outta Here).mp3", songArtistIDs: []int64{100}, want: []int64{1, 2}},
		{name: "sorted by ID", filename: "Wheezy x Metro Boomin.mp3", want: []int64{1, 2}},
		{name: "repeated name", filename: "Wheezy wheezy.mp3", want: []int64{2}},
		{name: "substring fallback", filename: "cashtrack.mp3", want: []int64{3}},
		{name: "extension ignored", filename: "song.cash", want: []int64{}},
		{name: "no patterns", filename: "song.mp3", patterns: []pattern{}, want: []int64{}},
		{name: "tie goes to the first", filename: "metro.mp3",
			patterns: []pattern{{term: "metro", producerID: 9}, {term: "metro", producerID: 4}}, want: []int64{9}},
		{name: "no overlapping claims", filename: "a bcd e.mp3",
			patterns: []pattern{{term: "a bcd", producerID: 1}, {term: "bcd e", producerID: 2}}, want: []int64{1}},
		{name: "whole word beats longer substring", filename: "abc defgh.mp3",
			patterns: []pattern{{term: "bc defg", producerID: 1}, {term: "abc", producerID: 2}}, want: []int64{2}},
		{name: "regex characters", filename: "Song [A$AP (P.) on X].mp3",
			patterns: []pattern{{term: "a$ap (p.) on x", producerID: 1}, {term: "s.ng", producerID: 2}}, want: []int64{1}},
		{name: "non-ASCII", filename: "Song (ÉLAN).mp3",
			patterns: []pattern{{term: "élan", producerID: 1}, {term: "", producerID: 2}}, want: []int64{1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.patterns == nil {
				tc.patterns = patterns
			}
			equal(t, "match", matchPatterns(tc.filename, tc.patterns, tc.songArtistIDs), tc.want)
		})
	}
}

func TestMatchProducersFromFilename(t *testing.T) {
	f := newFixture(t)
	restricted, other := f.artist("Restricted Artist"), f.artist("Other Artist")
	metro := f.producer("Metro Boomin", models.AliasInput{Name: "Metro", ArtistIDs: []int64{restricted}})
	wheezy := f.producer("Wheezy", models.AliasInput{Name: "Wheezy Outta Here"})
	f.producer("WHEEZY") // the older producer wins a tie

	for _, tc := range []struct {
		filename string
		artist   int64
		want     []int64
	}{
		{"Song [Metro] (Wheezy Outta Here).mp3", restricted, []int64{metro, wheezy}},
		{"Song [Metro].mp3", other, []int64{}},
		{"Metro Boomin x Wheezy.mp3", restricted, []int64{metro, wheezy}},
	} {
		got, err := matchProducersFromFilename(f.ctx, f.db, tc.filename, []int64{tc.artist})
		noErr(t, err)
		equal(t, tc.filename, got, tc.want)
	}
}

func TestDuplicateAliasIsRejected(t *testing.T) {
	f := newFixture(t)
	f.producer("A", models.AliasInput{Name: "Dupe"})
	if _, err := f.CreateProducerWithAliases(f.ctx, models.CreateProducerInput{
		Name: "B", Aliases: []models.AliasInput{{Name: "dupe"}}}); err == nil {
		t.Error("create accepted another producer's alias")
	}
	equal(t, "producers after rollback", f.int(`SELECT COUNT(*) FROM producers`), 1)

	c := f.producer("C", models.AliasInput{Name: "Own"})
	if _, err := f.UpdateProducerWithAliases(f.ctx, models.UpdateProducerInput{
		ID: c, Name: "Renamed", Aliases: []models.AliasInput{{Name: "DUPE"}}}); err == nil {
		t.Error("update accepted another producer's alias")
	}
	equal(t, "producer after rollback", f.int(
		`SELECT COUNT(*) FROM producers p JOIN producer_aliases a ON a.producer_id = p.id WHERE p.name = 'C' AND a.alias = 'Own'`), 1)
}

func TestUpdateProducerReplacesAliases(t *testing.T) {
	f := newFixture(t)
	artist := f.artist("Artist")
	id := f.producer("Metro Boomin", models.AliasInput{Name: "Metro", ArtistIDs: []int64{artist}})
	f.exec(`UPDATE producers SET created_at = 5`)

	updated, err := f.UpdateProducerWithAliases(f.ctx, models.UpdateProducerInput{
		ID: id, Name: "Metro B", Aliases: []models.AliasInput{{Name: "metro"}}})
	noErr(t, err)
	equal(t, "name", updated.Name, "Metro B")
	equal(t, "created", updated.CreatedAt, int64(5))

	producers, err := getProducersWithAliases(f.ctx, f.db)
	noErr(t, err)
	equal(t, "producer", producers[0].Producer, updated)
	equal(t, "aliases", len(producers[0].Aliases), 1)
	equal(t, "alias", producers[0].Aliases[0].Alias, "metro")
	equal(t, "restrictions", producers[0].Aliases[0].ArtistIDs, []int64{})
	equal(t, "restriction rows", f.int(`SELECT COUNT(*) FROM producer_alias_artists`), 0)

	_, err = f.UpdateProducerWithAliases(f.ctx, models.UpdateProducerInput{ID: 999, Name: "X"})
	if err == nil || err.Error() != "producer 999 not found" {
		t.Errorf("err = %v", err)
	}
}

func TestGetProducersWithAliases(t *testing.T) {
	f := newFixture(t)
	a, b := f.artist("A"), f.artist("B")
	f.producer("One", models.AliasInput{Name: "1", ArtistIDs: []int64{b, a}}, models.AliasInput{Name: "I"})
	f.producer("Two")
	f.producer("Three", models.AliasInput{Name: "3", ArtistIDs: []int64{b}})

	producers, err := getProducersWithAliases(f.ctx, f.db)
	noErr(t, err)
	got := map[string][]int64{}
	for _, p := range producers {
		for _, alias := range p.Aliases {
			equal(t, "producer ID", alias.ProducerID, p.ID)
			slices.Sort(alias.ArtistIDs)
			got[p.Name+"/"+alias.Alias] = alias.ArtistIDs
		}
	}
	equal(t, "aliases", got, map[string][]int64{"One/1": {a, b}, "One/I": {}, "Three/3": {b}})
	equal(t, "no aliases", producers[1].Aliases, []models.ProducerAlias{})
}

func TestDeleteProducerCascades(t *testing.T) {
	f := newFixture(t)
	artist := f.artist("Artist")
	id := f.producer("Metro Boomin", models.AliasInput{Name: "Metro", ArtistIDs: []int64{artist}})
	songID := f.song(models.CreateSongInput{Name: "Track", ArtistIDs: []int64{artist}, ProducerIDs: []int64{id}})

	noErr(t, f.DeleteProducer(f.ctx, id))

	for _, table := range []string{"producers", "producer_aliases", "producer_alias_artists", "song_producers"} {
		equal(t, table, f.int(`SELECT COUNT(*) FROM `+table), 0)
	}
	equal(t, "song producers", f.readable(songID).Producers, []models.Producer{})
}
