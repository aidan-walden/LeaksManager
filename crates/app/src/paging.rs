//! Songs table paging. Port of `clampSongsPage` from
//! `svelte/src/lib/components/inner-view/songs-table.ts`.

/// Clamp a zero-based `page` to the last page that still has songs (page 0
/// when there are none). A `songs_per_page` of 0 is treated as 1.
pub fn clamp_songs_page(page: usize, songs_count: usize, songs_per_page: usize) -> usize {
    let last_page = songs_count
        .div_ceil(songs_per_page.max(1))
        .saturating_sub(1);
    page.min(last_page)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn keeps_the_requested_page_when_it_is_still_valid() {
        assert_eq!(clamp_songs_page(1, 75, 25), 1);
    }

    #[test]
    fn clamps_to_the_last_remaining_page_after_deletions() {
        assert_eq!(clamp_songs_page(2, 50, 25), 1);
    }

    #[test]
    fn returns_the_first_page_when_there_are_no_songs_left() {
        assert_eq!(clamp_songs_page(3, 0, 25), 0);
    }
}
