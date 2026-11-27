//! Apple Music sync prompt state. Port of
//! `svelte/src/lib/stores/sync.svelte.ts`.

/// The last failed sync, shown on the prompt.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct SyncErrorState {
    pub message: String,
    pub failed_count: usize,
    pub total_count: usize,
    /// Milliseconds since the Unix epoch.
    pub timestamp: i64,
}

#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct SyncState {
    pub has_changes: bool,
    pub is_dismissed: bool,
    pub is_syncing: bool,
    pub is_apple_music_enabled: bool,
    pub last_sync_error: Option<SyncErrorState>,
}

impl SyncState {
    pub fn new() -> Self {
        Self::default()
    }

    /// Apply the sync setting and the unsynced flag from a library snapshot.
    /// `has_changes: None` keeps the current value.
    pub fn configure(&mut self, is_enabled: bool, has_changes: Option<bool>) {
        let has_changes = has_changes.unwrap_or(self.has_changes);
        self.is_apple_music_enabled = is_enabled;
        self.has_changes = is_enabled && has_changes;
        if !is_enabled {
            self.is_dismissed = false;
            self.is_syncing = false;
            self.last_sync_error = None;
        }
    }

    pub fn dismiss(&mut self) {
        self.is_dismissed = true;
    }

    pub fn start_sync(&mut self) {
        if !self.is_apple_music_enabled {
            return;
        }
        self.is_syncing = true;
        self.last_sync_error = None;
    }

    pub fn finish_sync(&mut self, success: bool, error: Option<SyncErrorState>) {
        self.is_syncing = false;

        if success {
            self.has_changes = false;
            self.is_dismissed = false;
            self.last_sync_error = None;
        } else if let Some(error) = error {
            self.last_sync_error = Some(error);
        }
    }

    pub fn clear_error(&mut self) {
        self.last_sync_error = None;
    }

    pub fn should_show(&self) -> bool {
        self.is_apple_music_enabled && self.has_changes && !self.is_dismissed
    }

    pub fn has_error(&self) -> bool {
        self.last_sync_error.is_some()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn clears_changes_on_successful_sync() {
        let mut state = SyncState::new();
        state.configure(true, Some(true));

        state.start_sync();
        assert!(state.is_syncing);

        state.finish_sync(true, None);
        assert!(!state.has_changes);
        assert!(!state.is_syncing);
    }
}
