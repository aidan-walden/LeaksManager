//! Producer create/edit dialog with alias rows (task 7.7). Port of
//! `features/create-producer-card.svelte`.
//!
//! Each alias row has a name and an optional artist restriction. Blank alias
//! names are dropped on save; an edit replaces the whole alias list. Tags carry
//! the producer's name but not its aliases, so only a rename rewrites the
//! credited songs' files.

use gpui_kit::component::{
    ActiveTheme as _, Disableable as _, IconName, Sizable as _,
    button::{Button, ButtonVariants as _},
    h_flex,
    input::{Input, InputState},
    label::Label,
    scroll::ScrollableElement as _,
    separator::Separator,
    v_flex,
};
use gpui_kit::*;
use leaks_core::domain::models::{
    AliasInput, CreateProducerInput, ProducerWithAliases, UpdateProducerInput,
};

use crate::actions::{names, run_action, toast_error};
use crate::components::form_dialog::{FormDialog, FormDialogOptions, FormFields, Submit};
use crate::components::multi_select::{MultiSelect, MultiSelectField};
use crate::state::LibraryState;

/// Opens "Create Producer" (`producer: None`) or "Edit Producer".
pub fn open_producer_dialog(
    state: Entity<LibraryState>,
    producer: Option<ProducerWithAliases>,
    window: &mut Window,
    cx: &mut App,
) -> Entity<FormDialog<ProducerForm>> {
    let options = if producer.is_some() {
        FormDialogOptions::new("Edit Producer").submit_label("Save Changes")
    } else {
        FormDialogOptions::new("Create Producer")
    };
    FormDialog::open(options, window, cx, move |window, cx| {
        ProducerForm::new(state, producer, window, cx)
    })
}

/// One alias row. `key` is stable for the row's lifetime and scopes its
/// element ids, so removing a row does not hand its widget state to the next.
struct AliasRow {
    key: usize,
    name: Entity<InputState>,
    artists: Entity<MultiSelect>,
}

pub(crate) struct ProducerForm {
    state: Entity<LibraryState>,
    /// The producer being edited (`None` when creating).
    editing: Option<(i64, String)>,
    name: Entity<InputState>,
    aliases: Vec<AliasRow>,
    next_key: usize,
}

impl ProducerForm {
    fn new(
        state: Entity<LibraryState>,
        producer: Option<ProducerWithAliases>,
        window: &mut Window,
        cx: &mut Context<FormDialog<Self>>,
    ) -> Self {
        let initial_name = producer
            .as_ref()
            .map(|p| p.producer.name.clone())
            .unwrap_or_default();
        let name = cx.new(|cx| {
            InputState::new(window, cx)
                .placeholder("Producer Name")
                .default_value(initial_name)
        });
        let mut form = Self {
            state,
            editing: producer
                .as_ref()
                .map(|p| (p.producer.id, p.producer.name.clone())),
            name,
            aliases: Vec::new(),
            next_key: 0,
        };
        for alias in producer.iter().flat_map(|p| &p.aliases) {
            form.push_alias(&alias.alias.alias, &alias.artist_ids, window, cx);
        }
        form
    }

    fn push_alias(
        &mut self,
        name: &str,
        artist_ids: &[i64],
        window: &mut Window,
        cx: &mut Context<FormDialog<Self>>,
    ) {
        let key = self.next_key;
        self.next_key += 1;
        let artists_data = self.state.read(cx).data().artists.clone();
        let name = name.to_string();
        let name = cx.new(|cx| {
            InputState::new(window, cx)
                .placeholder("e.g., Metro")
                .default_value(name)
        });
        let artists = cx.new(|cx| {
            MultiSelect::artists(
                ("alias-artists", key),
                &artists_data,
                artist_ids,
                window,
                cx,
            )
        });
        self.aliases.push(AliasRow { key, name, artists });
    }

    /// The aliases to save: trimmed, blank names dropped.
    fn valid_aliases(&self, cx: &App) -> Vec<AliasInput> {
        self.aliases
            .iter()
            .filter_map(|row| {
                let name = row.name.read(cx).value().trim().to_string();
                (!name.is_empty()).then(|| AliasInput {
                    name,
                    artist_ids: row.artists.read(cx).selected_ids(),
                })
            })
            .collect()
    }

    fn render_alias_row(
        &self,
        row: &AliasRow,
        busy: bool,
        cx: &mut Context<FormDialog<Self>>,
    ) -> AnyElement {
        let key = row.key;
        let muted = cx.theme().muted_foreground;
        v_flex()
            .id(("alias-row", key))
            .test_support()
            .gap_2()
            .rounded_lg()
            .border_1()
            .border_color(cx.theme().border)
            .p_3()
            .child(
                h_flex()
                    .items_center()
                    .justify_between()
                    .gap_2()
                    .child(Label::new("Alias Name").text_sm())
                    .child(
                        Button::new(("remove-alias", key))
                            .icon(IconName::Delete)
                            .ghost()
                            .small()
                            .disabled(busy)
                            .on_click(cx.listener(move |dialog, _, _, cx| {
                                dialog.fields.aliases.retain(|row| row.key != key);
                                cx.notify();
                            })),
                    ),
            )
            .child(Input::new(&row.name).id(("alias-name", key)).disabled(busy))
            .child(
                v_flex()
                    .mt_2()
                    .gap_2()
                    .child(
                        Label::new("Artist Restrictions (optional)")
                            .text_sm()
                            .text_color(muted),
                    )
                    .child(MultiSelectField::new(&row.artists).disabled(busy))
                    .child(
                        div()
                            .text_xs()
                            .text_color(muted)
                            .child("Leave empty for global alias, or select specific artists"),
                    ),
            )
            .into_any_element()
    }
}

impl FormFields for ProducerForm {
    fn render_fields(
        &mut self,
        busy: bool,
        _: &mut Window,
        cx: &mut Context<FormDialog<Self>>,
    ) -> AnyElement {
        let aliases = if self.aliases.is_empty() {
            div()
                .text_sm()
                .text_color(cx.theme().muted_foreground)
                .child("No aliases added. Aliases help match producers from filenames.")
                .into_any_element()
        } else {
            let mut rows = Vec::with_capacity(self.aliases.len());
            for row in &self.aliases {
                rows.push(self.render_alias_row(row, busy, cx));
            }
            div()
                .id("alias-list")
                .max_h(px(200.))
                .pr_4()
                .overflow_y_scrollbar()
                .child(v_flex().gap_3().children(rows))
                .into_any_element()
        };

        v_flex()
            .gap_6()
            .child(
                v_flex()
                    .gap_2()
                    .child(Label::new("Name"))
                    .child(Input::new(&self.name).id("name").disabled(busy)),
            )
            .child(Separator::horizontal())
            .child(
                v_flex()
                    .gap_4()
                    .child(
                        h_flex()
                            .items_center()
                            .justify_between()
                            .child(Label::new("Aliases"))
                            .child(
                                Button::new("add-alias")
                                    .outline()
                                    .small()
                                    .icon(IconName::Plus)
                                    .label("Add Alias")
                                    .disabled(busy)
                                    .on_click(cx.listener(|dialog, _, window, cx| {
                                        dialog.fields.push_alias("", &[], window, cx);
                                        cx.notify();
                                    })),
                            ),
                    )
                    .child(aliases),
            )
            .into_any_element()
    }

    fn submit(&mut self, window: &mut Window, cx: &mut Context<FormDialog<Self>>) -> Submit {
        // The web form's `required` name: an empty field does not submit. The
        // name is sent as typed, as the web form did.
        let name = self.name.read(cx).value().to_string();
        if name.is_empty() {
            return Submit::Abort;
        }
        let aliases = self.valid_aliases(cx);
        let state = self.state.clone();

        let Some((id, old_name)) = self.editing.clone() else {
            let input = CreateProducerInput { name, aliases };
            return Submit::run(run_action(
                &state,
                names::CREATE_PRODUCER_WITH_ALIASES,
                window,
                cx,
                move |lib| lib.create_producer(&input),
            ));
        };

        let renamed = name != old_name;
        let input = UpdateProducerInput { id, name, aliases };
        let save = run_action(
            &state,
            names::UPDATE_PRODUCER_WITH_ALIASES,
            window,
            cx,
            move |lib| lib.update_producer(&input),
        );
        Submit::run(
            cx.spawn_in(window, async move |_, cx| -> gpui_kit::Result<()> {
                save.await?;
                // Tags carry the producer's name but not its aliases, so only a
                // rename needs a rewrite.
                if renamed {
                    let write = cx.update(|window, cx| {
                        run_action(
                            &state,
                            names::WRITE_PRODUCER_METADATA,
                            window,
                            cx,
                            move |lib| lib.write_producer_metadata(id),
                        )
                    })?;
                    let batch = write.await?;
                    if batch.songs_failed > 0 {
                        cx.update(|window, cx| {
                            toast_error(window, cx, tag_write_failures(batch.songs_failed))
                        })?;
                    }
                }
                Ok(())
            }),
        )
    }
}

/// `notifyTagWriteFailures`: the database save succeeded, but some files keep
/// their old tags.
fn tag_write_failures(songs_failed: usize) -> String {
    let noun = if songs_failed == 1 { "song" } else { "songs" };
    format!("Could not write tags to {songs_failed} {noun}")
}

#[cfg(test)]
mod tests {
    use std::time::Duration;

    use gpui_kit::component::WindowExt as _;
    use gpui_kit::test::{TestAppContextExt as _, TestWindowExt as _};
    use gpui_kit::{AppContext as _, Entity, TestAppContext};
    use leaks_core::domain::models::{
        AliasInput, CreateArtistInput, CreateProducerInput, CreateSongInput,
    };
    use leaks_core::domain::songs::create_song;
    use leaks_core::library::Library;

    use super::{ProducerForm, open_producer_dialog, tag_write_failures};
    use crate::actions::{error_message, names};
    use crate::components::form_dialog::FormDialog;
    use crate::test_support::TestApp;

    #[test]
    fn tag_write_failure_text_is_pluralised() {
        assert_eq!(tag_write_failures(1), "Could not write tags to 1 song");
        assert_eq!(tag_write_failures(5), "Could not write tags to 5 songs");
    }

    fn seed_metro(lib: &Library) {
        let ada = lib
            .create_artist(&CreateArtistInput {
                name: "Ada".into(),
                ..Default::default()
            })
            .unwrap();
        lib.create_producer(&CreateProducerInput {
            name: "Metro Boomin".into(),
            aliases: vec![
                AliasInput {
                    name: "Metro".into(),
                    artist_ids: vec![ada.id],
                },
                AliasInput {
                    name: "MB".into(),
                    artist_ids: vec![],
                },
            ],
        })
        .unwrap();
    }

    /// [`seed_metro`] plus a song credited to the producer whose audio file is
    /// missing, so any tag rewrite of it fails and is reported.
    fn seed_credited(lib: &Library) {
        seed_metro(lib);
        let producer_id = lib.initial_data().unwrap().producers[0].producer.id;
        lib.with_connection(|db| {
            create_song(
                db,
                &CreateSongInput {
                    name: "Song".into(),
                    filepath: "uploads/songs/missing.mp3".into(),
                    producer_ids: vec![producer_id],
                    ..Default::default()
                },
            )
        })
        .unwrap();
    }

    async fn open(
        cx: &mut TestAppContext,
        app: &TestApp,
        edit_first: bool,
    ) -> Entity<FormDialog<ProducerForm>> {
        let state = app.state.clone();
        let producer = edit_first.then(|| {
            app.state
                .read_with(cx, |s, _| s.data().producers.first().cloned())
                .expect("a producer to edit")
        });
        let form = cx
            .update_window(app.window.into(), |_, window, cx| {
                open_producer_dialog(state, producer, window, cx)
            })
            .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(2), |window, _| {
            window.try_find("dialog").is_some()
        })
        .await;
        cx.update_window(app.window.into(), |_, window, cx| window.render_frame(cx))
            .unwrap();
        form
    }

    /// Spec "Alias already used": saving alias "metro" while another producer
    /// has "Metro" is rejected with a toast naming the conflict; the dialog
    /// stays open with the input intact and nothing is created.
    #[gpui_kit::test]
    async fn duplicate_alias_notifies_and_keeps_dialog_open(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, seed_metro);
        open(cx, &app, false).await;
        cx.update_window(app.window.into(), |_, window, cx| {
            let mut dialog = window.within("dialog");
            dialog.click("name", cx);
            dialog.input("Other", cx);
            dialog.click("add-alias", cx);
            window.render_frame(cx);
            let mut dialog = window.within("dialog");
            dialog.click(("alias-name", 0usize), cx);
            dialog.input("metro", cx);
            window.render_frame(cx);
            window.within("dialog").click("submit", cx);
        })
        .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(5), |window, _| {
            window.try_find("notification").is_some()
        })
        .await;
        cx.run_until_parked();
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            assert!(window.has_active_dialog(cx), "dialog stays open");
            assert!(
                window.try_find("notification").is_some(),
                "error toast shown"
            );
            let dialog = window.within("dialog");
            assert_eq!(dialog.find("name").value(), Some("Other"));
            assert_eq!(dialog.find(("alias-name", 0usize)).value(), Some("metro"));
        })
        .unwrap();
        let names: Vec<String> = app.state.read_with(cx, |s, _| {
            s.data()
                .producers
                .iter()
                .map(|p| p.producer.name.clone())
                .collect()
        });
        assert_eq!(names, ["Metro Boomin"], "nothing was created");
        // The toast's text (the kit keeps it private): the action name plus
        // the core's message, as `run_action` formats it.
        let err = app
            .library
            .create_producer(&CreateProducerInput {
                name: "Other".into(),
                aliases: vec![AliasInput {
                    name: "metro".into(),
                    artist_ids: vec![],
                }],
            })
            .unwrap_err();
        assert_eq!(
            error_message(names::CREATE_PRODUCER_WITH_ALIASES, &err),
            "CreateProducerWithAliases: alias \"metro\" already exists for another producer"
        );
    }

    /// Spec "Keeping its own alias": an edit saved unchanged succeeds (no
    /// toast, dialog closes) and keeps the aliases and their restrictions.
    /// Without a rename no tags are rewritten (the failing rewrite would toast).
    #[gpui_kit::test]
    async fn edit_saved_unchanged_keeps_aliases(cx: &mut TestAppContext) {
        // The credited song's file is missing: a tag rewrite would toast.
        let app = TestApp::open_with(cx, seed_credited);
        let before = app
            .state
            .read_with(cx, |s, _| s.data().producers[0].aliases.clone());
        let form = open(cx, &app, true).await;
        assert_eq!(form.read_with(cx, |f, _| f.fields.aliases.len()), 2);
        cx.update_window(app.window.into(), |_, window, cx| {
            assert_eq!(
                window.within("dialog").find("submit").label(),
                Some("Save Changes")
            );
            window.within("dialog").click("submit", cx);
        })
        .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(5), |window, cx| {
            !window.has_active_dialog(cx)
        })
        .await;
        cx.run_until_parked();
        cx.update_window(app.window.into(), |_, window, _| {
            assert!(window.try_find("notification").is_none());
        })
        .unwrap();
        let after = app
            .state
            .read_with(cx, |s, _| s.data().producers[0].aliases.clone());
        let strip = |a: &[leaks_core::domain::models::ProducerAliasWithArtists]| {
            a.iter()
                .map(|a| (a.alias.alias.clone(), a.artist_ids.clone()))
                .collect::<Vec<_>>()
        };
        assert_eq!(strip(&after), strip(&before));
    }

    /// Removing a row and leaving a new row blank: the edit replaces the alias
    /// list with what is left, blank names dropped.
    #[gpui_kit::test]
    async fn edit_replaces_aliases_and_drops_blank_rows(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, seed_metro);
        let form = open(cx, &app, true).await;
        cx.update_window(app.window.into(), |_, window, cx| {
            // Rows 0 ("Metro") and 1 ("MB"): remove "Metro", add a blank row.
            window.within("dialog").click(("remove-alias", 0usize), cx);
            window.render_frame(cx);
            window.within("dialog").click("add-alias", cx);
            window.render_frame(cx);
        })
        .unwrap();
        assert_eq!(form.read_with(cx, |f, _| f.fields.aliases.len()), 2);
        cx.update_window(app.window.into(), |_, window, cx| {
            window.within("dialog").click("submit", cx);
        })
        .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(5), |window, cx| {
            !window.has_active_dialog(cx)
        })
        .await;
        cx.run_until_parked();
        let aliases: Vec<String> = app.state.read_with(cx, |s, _| {
            s.data().producers[0]
                .aliases
                .iter()
                .map(|a| a.alias.alias.clone())
                .collect()
        });
        assert_eq!(aliases, ["MB"]);
    }

    /// Spec "Renaming rewrites tags": a rename rewrites the credited songs'
    /// files; the one that cannot be written is reported, and the save itself
    /// succeeds (the dialog closes).
    #[gpui_kit::test]
    async fn rename_rewrites_tags_and_reports_failures(cx: &mut TestAppContext) {
        let app = TestApp::open_with(cx, seed_credited);
        open(cx, &app, true).await;
        cx.update_window(app.window.into(), |_, window, cx| {
            let mut dialog = window.within("dialog");
            dialog.click("name", cx);
            dialog.press("secondary-a", cx);
            dialog.input("Metro", cx);
            window.render_frame(cx);
            window.within("dialog").click("submit", cx);
        })
        .unwrap();
        cx.wait_for(app.window.into(), Duration::from_secs(5), |window, cx| {
            !window.has_active_dialog(cx) && window.try_find("notification").is_some()
        })
        .await;
        let name = app
            .state
            .read_with(cx, |s, _| s.data().producers[0].producer.name.clone());
        assert_eq!(name, "Metro");
        assert_eq!(
            app.library
                .write_producer_metadata(
                    app.state
                        .read_with(cx, |s, _| s.data().producers[0].producer.id)
                )
                .unwrap()
                .songs_failed,
            1,
            "the rewrite the dialog ran reports the missing file"
        );
    }
}
