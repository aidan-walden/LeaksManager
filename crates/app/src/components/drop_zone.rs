//! External file drop target (hand-built; the kit has no drop zone) with an
//! optional click-to-pick native file prompt. Port of the web
//! `FileDropZone` used by the songs table, album cards and artwork tabs.
//!
//! ```ignore
//! DropZone::new("artwork-drop", FileKind::Image)
//!     .single()
//!     .clickable("Use as artwork")
//!     .disabled(busy)
//!     .on_files(move |paths, window, cx| { /* Vec<PathBuf>, already filtered */ })
//!     .child(preview_or_placeholder)
//! ```
//!
//! Dropped and picked paths are filtered by extension (`PathPromptOptions` has
//! no type filter in this GPUI). If nothing passes, `on_files` is not called.

use std::path::{Path, PathBuf};
use std::rc::Rc;

use gpui_kit::component::ActiveTheme as _;
use gpui_kit::prelude::FluentBuilder as _;
use gpui_kit::*;

pub const IMAGE_EXTENSIONS: &[&str] = &["png", "jpg", "jpeg", "webp", "gif", "bmp"];
/// Audio files the import accepts (the formats tag writing supports, plus
/// what the web `audio/*` filter let through that the reader understands).
pub const AUDIO_EXTENSIONS: &[&str] = &["mp3", "flac", "m4a", "mp4", "aac", "ogg", "oga", "wav"];

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum FileKind {
    Image,
    Audio,
    Any,
}

impl FileKind {
    pub fn accepts(self, path: &Path) -> bool {
        let extensions = match self {
            FileKind::Image => IMAGE_EXTENSIONS,
            FileKind::Audio => AUDIO_EXTENSIONS,
            FileKind::Any => return true,
        };
        path.extension()
            .and_then(|e| e.to_str())
            .is_some_and(|e| extensions.contains(&e.to_ascii_lowercase().as_str()))
    }

    /// Keeps the paths this kind accepts, in order.
    pub fn filter(self, paths: &[PathBuf]) -> Vec<PathBuf> {
        paths.iter().filter(|p| self.accepts(p)).cloned().collect()
    }
}

type OnFiles = Rc<dyn Fn(Vec<PathBuf>, &mut Window, &mut App)>;

#[derive(IntoElement)]
pub struct DropZone {
    id: ElementId,
    kind: FileKind,
    multiple: bool,
    prompt: Option<SharedString>,
    disabled: bool,
    on_files: Option<OnFiles>,
    children: Vec<AnyElement>,
    style: StyleRefinement,
}

impl DropZone {
    pub fn new(id: impl Into<ElementId>, kind: FileKind) -> Self {
        Self {
            id: id.into(),
            kind,
            multiple: true,
            prompt: None,
            disabled: false,
            on_files: None,
            children: Vec::new(),
            style: StyleRefinement::default(),
        }
    }

    /// Accept one file only (the first accepted path is passed on).
    pub fn single(mut self) -> Self {
        self.multiple = false;
        self
    }

    /// Clicking opens the native file prompt with this prompt text.
    pub fn clickable(mut self, prompt: impl Into<SharedString>) -> Self {
        self.prompt = Some(prompt.into());
        self
    }

    pub fn disabled(mut self, disabled: bool) -> Self {
        self.disabled = disabled;
        self
    }

    pub fn on_files(mut self, f: impl Fn(Vec<PathBuf>, &mut Window, &mut App) + 'static) -> Self {
        self.on_files = Some(Rc::new(f));
        self
    }
}

impl ParentElement for DropZone {
    fn extend(&mut self, elements: impl IntoIterator<Item = AnyElement>) {
        self.children.extend(elements);
    }
}

impl Styled for DropZone {
    fn style(&mut self) -> &mut StyleRefinement {
        &mut self.style
    }
}

fn deliver(
    kind: FileKind,
    multiple: bool,
    paths: &[PathBuf],
    on_files: &OnFiles,
    window: &mut Window,
    cx: &mut App,
) {
    let mut accepted = kind.filter(paths);
    if !multiple {
        accepted.truncate(1);
    }
    if !accepted.is_empty() {
        on_files(accepted, window, cx);
    }
}

impl RenderOnce for DropZone {
    fn render(self, _: &mut Window, cx: &mut App) -> impl IntoElement {
        let accent = cx.theme().accent;
        let border = cx.theme().border;
        let Self {
            id,
            kind,
            multiple,
            prompt,
            disabled,
            on_files,
            children,
            style,
        } = self;

        let mut el = div().id(id).test_support();
        *el.style() = style;
        el.border_color(border)
            .children(children)
            .when_some(on_files.clone().filter(|_| !disabled), |el, on_files| {
                el.drag_over::<ExternalPaths>(move |style, _, _, _| style.bg(accent))
                    .on_drop(move |paths: &ExternalPaths, window, cx| {
                        deliver(kind, multiple, paths.paths(), &on_files, window, cx);
                    })
            })
            .when_some(
                on_files.filter(|_| !disabled).zip(prompt),
                |el, (on_files, prompt)| {
                    el.cursor_pointer().on_click(move |_, window, cx| {
                        let rx = cx.prompt_for_paths(PathPromptOptions {
                            files: true,
                            directories: false,
                            multiple,
                            prompt: Some(prompt.clone()),
                        });
                        let on_files = on_files.clone();
                        let window_handle = window.window_handle();
                        cx.spawn(async move |cx| {
                            let paths = match rx.await {
                                Ok(Ok(Some(paths))) => paths,
                                Ok(Err(err)) => {
                                    eprintln!("[drop-zone] file prompt failed: {err:#}");
                                    return;
                                }
                                _ => return, // cancelled
                            };
                            window_handle
                                .update(cx, |_, window, cx| {
                                    deliver(kind, multiple, &paths, &on_files, window, cx)
                                })
                                .ok();
                        })
                        .detach();
                    })
                },
            )
    }
}

#[cfg(test)]
mod tests {
    use std::path::PathBuf;

    use super::FileKind;

    #[test]
    fn filters_by_extension_case_insensitively() {
        let paths = vec![
            PathBuf::from("/a/cover.PNG"),
            PathBuf::from("/a/song.mp3"),
            PathBuf::from("/a/notes.txt"),
            PathBuf::from("/a/noext"),
        ];
        assert_eq!(
            FileKind::Image.filter(&paths),
            [PathBuf::from("/a/cover.PNG")]
        );
        assert_eq!(
            FileKind::Audio.filter(&paths),
            [PathBuf::from("/a/song.mp3")]
        );
        assert_eq!(FileKind::Any.filter(&paths).len(), 4);
    }

    use gpui_kit::test::TestWindowExt as _;
    use gpui_kit::{
        AppContext as _, Context, Entity, ExternalPaths, FileDropEvent, IntoElement,
        ParentElement as _, PlatformInput, Render, Styled as _, TestAppContext, Window, div, px,
    };

    use super::DropZone;
    use crate::test_support::TestApp;

    struct Holder {
        received: Vec<Vec<PathBuf>>,
    }

    impl Render for Holder {
        fn render(&mut self, _: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
            let this = cx.entity();
            div().size_full().child(
                DropZone::new("drop", FileKind::Image)
                    .single()
                    .size(px(200.))
                    .on_files(move |paths, _, cx| {
                        this.update(cx, |h, _| h.received.push(paths));
                    })
                    .child("Drop here"),
            )
        }
    }

    fn drop_paths(cx: &mut TestAppContext, app: &TestApp, paths: Vec<PathBuf>) {
        cx.update_window(app.window.into(), |_, window, cx| {
            window.render_frame(cx);
            let position = window.find("drop").bounds().center();
            let paths = ExternalPaths(paths.into());
            window.dispatch_event(
                PlatformInput::FileDrop(FileDropEvent::Entered { position, paths }),
                cx,
            );
            window.dispatch_event(
                PlatformInput::FileDrop(FileDropEvent::Pending { position }),
                cx,
            );
            window.dispatch_event(
                PlatformInput::FileDrop(FileDropEvent::Submit { position }),
                cx,
            );
        })
        .unwrap();
        cx.run_until_parked();
    }

    /// A simulated drop delivers only accepted paths (one, with `single`),
    /// and a drop with nothing accepted does not call back.
    #[gpui_kit::test]
    fn simulated_drop_delivers_filtered_paths(cx: &mut TestAppContext) {
        let app = TestApp::open(cx);
        let holder: Entity<Holder> = cx
            .update_window(app.window.into(), |_, window, cx| {
                let holder = cx.new(|_| Holder { received: vec![] });
                let child = holder.clone();
                use gpui_kit::component::WindowExt as _;
                window.open_dialog(cx, move |dialog, _, _| dialog.child(child.clone()));
                holder
            })
            .unwrap();
        cx.run_until_parked();

        drop_paths(
            cx,
            &app,
            vec![
                PathBuf::from("/x/notes.txt"),
                PathBuf::from("/x/a.png"),
                PathBuf::from("/x/b.jpg"),
            ],
        );
        drop_paths(cx, &app, vec![PathBuf::from("/x/song.mp3")]);
        assert_eq!(
            holder.read_with(cx, |h, _| h.received.clone()),
            [vec![PathBuf::from("/x/a.png")]]
        );
    }
}
